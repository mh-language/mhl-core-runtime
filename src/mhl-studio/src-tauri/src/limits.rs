//! How much of the account's quota each agent has used, per window (5 hours,
//! weekly), and when the window resets. Each CLI tells it its own way:
//!
//! - Codex: `codex app-server`, method `account/rateLimits/read`. Asked on
//!   demand, without calling a model.
//! - Claude Code: only the `rate_limit_event` of its stream-json, inside a
//!   call. The chat keeps the last one it sees (`chat.rs` `follow`) in
//!   `<cache>/limits/claude.json`; here it becomes "seen X ago".
//! - Copilot, Devin and Antigravity: no source outside a call.

use std::path::Path;
use std::time::UNIX_EPOCH;

use serde::Serialize;
use serde_json::{json, Value};
use tauri::{AppHandle, Manager};

/// Where the last `rate_limit_event` of Claude Code is kept, under the app cache.
pub const CLAUDE_LIMITS_FILE: &str = "limits/claude.json";

#[derive(Debug, Serialize, PartialEq)]
pub struct Window {
    /// "5 hours", "weekly", ...
    name: String,
    /// 0–100; None when the CLI only gives the state, not the percentage.
    used_pct: Option<f64>,
    /// Seconds since the epoch; 0 = unknown.
    resets_at: i64,
}

#[derive(Debug, Default, Serialize, PartialEq)]
pub struct AgentLimits {
    agent: String,
    /// query (read now) | last_call (the most recent seen) | none
    source: &'static str,
    /// When the value was read (ms since the epoch); 0 without one.
    seen_ms: i64,
    windows: Vec<Window>,
    plan: String,
    /// The window that is blocking calls ("5 hours", ...); "" if none.
    blocked: String,
    error: String,
}

fn now_ms() -> i64 {
    std::time::SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_millis() as i64)
        .unwrap_or(0)
}

/// A window's name from its length in minutes.
fn window_name(minutes: i64) -> String {
    match minutes {
        300 => "5 hours".into(),
        1440 => "daily".into(),
        10080 => "weekly".into(),
        m if m > 0 && m % 1440 == 0 => format!("{} days", m / 1440),
        m if m > 0 && m % 60 == 0 => format!("{} hours", m / 60),
        m => format!("{m} min"),
    }
}

/// A Claude window's name from its key (`five_hour`, `seven_day`, `seven_day_opus`, ...).
fn claude_window_name(key: &str) -> String {
    match key {
        "five_hour" => "5 hours".into(),
        "seven_day" => "weekly".into(),
        other => match other.strip_prefix("seven_day_") {
            Some(model) => {
                let mut c = model.chars();
                let model = c
                    .next()
                    .map(|f| f.to_uppercase().collect::<String>() + c.as_str())
                    .unwrap_or_default();
                format!("weekly ({model})")
            }
            None => other.replace('_', " "),
        },
    }
}

/// The `result` of Codex's `account/rateLimits/read`.
pub fn parse_codex(result: &Value) -> AgentLimits {
    let limits = result.get("rateLimits").cloned().unwrap_or(Value::Null);
    let window = |key: &str| {
        let w = limits.get(key).filter(|w| w.is_object())?;
        let minutes = w.get("windowDurationMins").and_then(Value::as_i64).unwrap_or(0);
        Some(Window {
            name: window_name(minutes),
            used_pct: w.get("usedPercent").and_then(Value::as_f64),
            resets_at: w.get("resetsAt").and_then(Value::as_i64).unwrap_or(0),
        })
    };
    let windows: Vec<Window> = ["primary", "secondary"].into_iter().filter_map(window).collect();
    let blocked = match limits.get("rateLimitReachedType").and_then(Value::as_str) {
        Some(t) if !t.is_empty() => windows
            .iter()
            .find(|w| w.used_pct.is_some_and(|p| p >= 100.0))
            .map(|w| w.name.clone())
            .unwrap_or_else(|| t.to_string()),
        _ => String::new(),
    };
    AgentLimits {
        agent: "codex".into(),
        source: "query",
        seen_ms: now_ms(),
        plan: limits.get("planType").and_then(Value::as_str).unwrap_or("").into(),
        error: if windows.is_empty() {
            "Codex reported no limits for this account".into()
        } else {
            String::new()
        },
        windows,
        blocked,
    }
}

/// The kept `rate_limit_event` line of Claude Code.
pub fn parse_claude(line: &str, seen_ms: i64) -> AgentLimits {
    let mut out = AgentLimits {
        agent: "claude".into(),
        source: "last_call",
        seen_ms,
        ..Default::default()
    };
    let Ok(event) = serde_json::from_str::<Value>(line) else {
        out.error = "the kept limits record cannot be read".into();
        return out;
    };
    let info = event.get("rate_limit_info").cloned().unwrap_or(Value::Null);
    let resets = |v: &Value| v.get("resetsAt").and_then(Value::as_i64).unwrap_or(0);
    if let Some(windows) = info.get("unifiedWindows").and_then(Value::as_object) {
        out.windows = windows
            .iter()
            .filter(|(_, w)| w.is_object())
            .map(|(key, w)| Window {
                name: claude_window_name(key),
                used_pct: w
                    .get("utilization")
                    .and_then(Value::as_f64)
                    .map(|u| (u * 1000.0).round() / 10.0),
                resets_at: resets(w),
            })
            .collect();
        // 5 hours before weekly, the per-model ones last.
        out.windows.sort_by_key(|w| match w.name.as_str() {
            "5 hours" => 0,
            "weekly" => 1,
            _ => 2,
        });
    }
    let kind = info.get("rateLimitType").and_then(Value::as_str).unwrap_or("");
    if out.windows.is_empty() && !kind.is_empty() {
        out.windows.push(Window {
            name: claude_window_name(kind),
            used_pct: None,
            resets_at: resets(&info),
        });
    }
    if info.get("status").and_then(Value::as_str) == Some("rejected") {
        out.blocked = claude_window_name(kind);
    }
    out
}

/// `line` of an agent's live file is Claude Code's `rate_limit_event`.
pub fn is_claude_limits(line: &str) -> bool {
    line.contains("\"rate_limit_event\"")
        && serde_json::from_str::<Value>(line)
            .is_ok_and(|v| v.get("type").and_then(Value::as_str) == Some("rate_limit_event"))
}

/// Keeps `line` as the last limits seen. Best effort: a turn never fails for it.
pub fn keep_claude_limits(path: &Path, line: &str) {
    if let Some(dir) = path.parent() {
        let _ = std::fs::create_dir_all(dir);
    }
    let _ = std::fs::write(path, line);
}

async fn codex_limits() -> AgentLimits {
    let cwd = std::env::temp_dir();
    let messages = [
        json!({"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": {"clientInfo": {"name": "mhl-studio", "version": env!("CARGO_PKG_VERSION")}}}),
        json!({"jsonrpc": "2.0", "method": "initialized"}),
        json!({"jsonrpc": "2.0", "id": 2, "method": "account/rateLimits/read"}),
    ];
    match crate::agents::rpc("codex", &["app-server"], &cwd, &messages, 2).await {
        Ok(result) => parse_codex(&result),
        Err(e) => AgentLimits {
            agent: "codex".into(),
            source: "query",
            error: format!("asking Codex for its limits: {e}"),
            ..Default::default()
        },
    }
}

fn claude_limits(cache: &Path) -> AgentLimits {
    let path = cache.join(CLAUDE_LIMITS_FILE);
    let (Ok(line), Ok(meta)) = (std::fs::read_to_string(&path), std::fs::metadata(&path)) else {
        return AgentLimits {
            agent: "claude".into(),
            source: "none",
            ..Default::default()
        };
    };
    let seen = meta
        .modified()
        .ok()
        .and_then(|t| t.duration_since(UNIX_EPOCH).ok())
        .map(|d| d.as_millis() as i64)
        .unwrap_or(0);
    parse_claude(line.trim(), seen)
}

/// The usage limits of `agent`'s account. Never fails: an agent with no
/// source comes back with `source: "none"`, a failed query with `error`.
#[tauri::command]
pub async fn agent_limits(app: AppHandle, agent: String) -> Result<AgentLimits, String> {
    Ok(match agent.as_str() {
        "codex" => codex_limits().await,
        "claude" => {
            let cache = app
                .path()
                .app_cache_dir()
                .map_err(|e| format!("locating the cache directory: {e}"))?;
            claude_limits(&cache)
        }
        other => AgentLimits {
            agent: other.into(),
            source: "none",
            ..Default::default()
        },
    })
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn codex_rate_limits_from_app_server() {
        let v: Value = serde_json::from_str(
            r#"{"rateLimits":{"limitId":"codex","primary":{"usedPercent":1,"windowDurationMins":10080,"resetsAt":1795023335},"secondary":{"usedPercent":100,"windowDurationMins":300,"resetsAt":1794600000},"credits":{"hasCredits":false},"planType":"prolite","rateLimitReachedType":"rate_limit_reached"}}"#,
        )
        .unwrap();
        let l = parse_codex(&v);
        assert_eq!(
            l.windows,
            [
                Window { name: "weekly".into(), used_pct: Some(1.0), resets_at: 1795023335 },
                Window { name: "5 hours".into(), used_pct: Some(100.0), resets_at: 1794600000 },
            ]
        );
        assert_eq!((l.plan.as_str(), l.blocked.as_str(), l.source), ("prolite", "5 hours", "query"));
        assert!(parse_codex(&json!({"rateLimits": {"primary": null}})).error.contains("no limits"));
    }

    #[test]
    fn claude_rate_limit_event_windows() {
        let line = r#"{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","resetsAt":1794586800,"rateLimitType":"five_hour","overageStatus":"rejected","unifiedWindows":{"seven_day":{"utilization":0.43,"resetsAt":1794589200},"five_hour":{"utilization":0.07,"resetsAt":1794586800},"seven_day_opus":{"utilization":0.1,"resetsAt":1794589200}}}}"#;
        assert!(is_claude_limits(line));
        assert!(!is_claude_limits(r#"{"type":"assistant","text":"\"rate_limit_event\""}"#));
        let l = parse_claude(line, 42);
        let names: Vec<(&str, Option<f64>)> = l.windows.iter().map(|w| (w.name.as_str(), w.used_pct)).collect();
        assert_eq!(names, [("5 hours", Some(7.0)), ("weekly", Some(43.0)), ("weekly (Opus)", Some(10.0))]);
        assert_eq!((l.seen_ms, l.blocked.as_str()), (42, ""));

        // Without the windows (an older version, or a refusal): only the kind and the reset.
        let rejected = parse_claude(
            r#"{"type":"rate_limit_event","rate_limit_info":{"status":"rejected","resetsAt":1793289000,"rateLimitType":"five_hour"}}"#,
            1,
        );
        assert_eq!(rejected.windows, [Window { name: "5 hours".into(), used_pct: None, resets_at: 1793289000 }]);
        assert_eq!(rejected.blocked, "5 hours");
        assert!(!parse_claude("junk", 1).error.is_empty());
    }

    #[test]
    fn claude_without_a_record_has_no_source() {
        let dir = std::env::temp_dir().join(format!("mhl-studio-limits-{}", std::process::id()));
        let _ = std::fs::remove_dir_all(&dir);
        assert_eq!(claude_limits(&dir).source, "none");
        keep_claude_limits(
            &dir.join(CLAUDE_LIMITS_FILE),
            r#"{"type":"rate_limit_event","rate_limit_info":{"unifiedWindows":{"five_hour":{"utilization":0.5,"resetsAt":1}}}}"#,
        );
        let l = claude_limits(&dir);
        assert_eq!((l.source, l.windows.len()), ("last_call", 1));
        assert!(l.seen_ms > 0);
        std::fs::remove_dir_all(&dir).unwrap();
    }
}
