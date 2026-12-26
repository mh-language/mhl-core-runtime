//! The coding CLIs the chat can use, and what each one offers.
//!
//! The catalogue is fixed (`AGENTS`, the same ids `agent/chat.mh`'s
//! `CoderSelector` knows). Two questions are answered here, both by the CLIs
//! themselves and neither by calling a model:
//!
//! - **which are installed** (`installed_agents`): the ones whose executable
//!   is on the PATH the sidecar inherits;
//! - **which models one has** (`agent_models`): each CLI is asked in its own
//!   way — `devin models list`, `codex debug models`, `agy models`,
//!   Copilot's ACP `session/new` — and Claude Code, which has no such
//!   command, gets the documented aliases of `--model`.
//!
//! A list that cannot be fetched is an error the picker shows; it still
//! takes a model typed by hand.

use std::path::Path;
use std::process::Stdio;
use std::time::Duration;

use serde::{Deserialize, Serialize};
use serde_json::{json, Value};
use tokio::io::{AsyncBufReadExt, AsyncReadExt, AsyncWriteExt, BufReader};
use tokio::process::Command;

use crate::shellenv::find_in_path;

/// Agent id → the executable chat.mh runs for it, in the picker's order.
pub const AGENTS: [(&str, &str); 5] = [
    ("codex", "codex"),
    ("claude", "claude"),
    ("devin", "devin"),
    ("antigravity", "agy"),
    ("copilot", "copilot"),
];

const TIMEOUT: Duration = Duration::from_secs(30);

/// A model a CLI offers.
#[derive(Clone, Debug, Serialize, PartialEq)]
pub struct CliModel {
    pub id: String,
    pub label: String,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub description: String,
    /// The family it is listed under (Devin groups its models).
    #[serde(skip_serializing_if = "String::is_empty")]
    pub group: String,
    /// The effort it runs with when none is asked for, when the CLI says so (Codex).
    #[serde(skip_serializing_if = "String::is_empty")]
    pub default_effort: String,
}

fn model(id: &str, label: &str, description: &str) -> CliModel {
    CliModel {
        id: id.into(),
        label: if label.is_empty() { id.into() } else { label.into() },
        description: description.into(),
        group: String::new(),
        default_effort: String::new(),
    }
}

/// The agents of `AGENTS` whose executable is in `path`.
pub fn agents_in(path: &str) -> Vec<&'static str> {
    AGENTS
        .iter()
        .filter(|(_, binary)| find_in_path(binary, path).is_some())
        .map(|(agent, _)| *agent)
        .collect()
}

/// The agents whose CLI the sidecar will find on this machine.
#[tauri::command]
pub fn installed_agents() -> Vec<&'static str> {
    agents_in(&std::env::var("PATH").unwrap_or_default())
}

/// `name args`, resolved on PATH here: on Windows a CLI installed by npm is
/// a `.cmd`, which a bare name would not find.
fn cli(name: &str, args: &[&str]) -> Result<Command, String> {
    let path = std::env::var("PATH").unwrap_or_default();
    let exe = find_in_path(name, &path).ok_or_else(|| format!("{name} was not found on your PATH"))?;
    let mut cmd = Command::new(exe);
    cmd.args(args).kill_on_drop(true);
    #[cfg(windows)]
    cmd.creation_flags(0x0800_0000);
    Ok(cmd)
}

async fn cli_output(label: &str, name: &str, args: &[&str]) -> Result<Vec<u8>, String> {
    let mut cmd = cli(name, args)?;
    cmd.stdin(Stdio::null());
    let output = match tokio::time::timeout(TIMEOUT, cmd.output()).await {
        Err(_) => return Err(format!("listing {label}'s models: timed out (30s)")),
        Ok(Err(e)) => return Err(format!("listing {label}'s models: {e}")),
        Ok(Ok(output)) => output,
    };
    if !output.status.success() {
        let detail = String::from_utf8_lossy(&output.stderr).trim().to_string();
        return Err(format!(
            "listing {label}'s models: {}",
            if detail.is_empty() { output.status.to_string() } else { detail }
        ));
    }
    Ok(output.stdout)
}

#[derive(Deserialize)]
struct DevinModels {
    #[serde(default)]
    families: Vec<DevinFamily>,
}

#[derive(Deserialize)]
struct DevinFamily {
    #[serde(default)]
    family_label: String,
    #[serde(default)]
    variants: Vec<DevinVariant>,
}

#[derive(Deserialize)]
struct DevinVariant {
    #[serde(default)]
    model_uid: String,
    #[serde(default)]
    label: String,
    #[serde(default)]
    cost_summary: String,
}

/// `devin models list --format json`: families of variants, each with a price summary.
pub fn parse_devin_models(data: &[u8]) -> Result<Vec<CliModel>, String> {
    let response: DevinModels =
        serde_json::from_slice(data).map_err(|e| format!("reading Devin's models: {e}"))?;
    let models: Vec<CliModel> = response
        .families
        .into_iter()
        .flat_map(|family| {
            let group = family.family_label;
            family
                .variants
                .into_iter()
                .filter(|v| !v.model_uid.is_empty())
                .map(move |v| CliModel {
                    group: group.clone(),
                    ..model(&v.model_uid, &v.label, &v.cost_summary)
                })
        })
        .collect();
    non_empty(models, "Devin")
}

#[derive(Deserialize)]
struct CodexModels {
    #[serde(default)]
    models: Vec<CodexModel>,
}

#[derive(Deserialize)]
struct CodexModel {
    #[serde(default)]
    slug: String,
    #[serde(default)]
    display_name: String,
    #[serde(default)]
    description: String,
    #[serde(default)]
    visibility: String,
    #[serde(default)]
    default_reasoning_level: String,
}

/// `codex debug models`: a debug subcommand with no stable contract, so
/// only models marked `list` are offered and an unknown shape is an error.
pub fn parse_codex_models(data: &[u8]) -> Result<Vec<CliModel>, String> {
    let response: CodexModels =
        serde_json::from_slice(data).map_err(|e| format!("reading Codex's models: {e}"))?;
    let models = response
        .models
        .into_iter()
        .filter(|m| !m.slug.is_empty() && m.visibility == "list")
        .map(|m| CliModel {
            default_effort: m.default_reasoning_level.clone(),
            ..model(&m.slug, &m.display_name, &m.description)
        })
        .collect();
    non_empty(models, "Codex")
}

/// `agy models`: one `<id>\t<label>` per line; anything else is ignored.
pub fn parse_antigravity_models(data: &[u8]) -> Result<Vec<CliModel>, String> {
    let models = String::from_utf8_lossy(data)
        .lines()
        .filter_map(|line| {
            let (id, label) = line.split_once('\t')?;
            let id = id.trim();
            (!id.is_empty() && !id.contains(char::is_whitespace)).then(|| model(id, label.trim(), ""))
        })
        .collect();
    non_empty(models, "Antigravity")
}

/// Claude Code has no command that lists models: the documented aliases of `--model`.
pub fn claude_models() -> Vec<CliModel> {
    [
        ("sonnet", "Sonnet (latest)"),
        ("opus", "Opus (latest)"),
        ("fable", "Fable (latest)"),
        ("haiku", "Haiku (latest)"),
    ]
    .into_iter()
    .map(|(id, label)| model(id, label, ""))
    .collect()
}

/// Copilot's catalogue, from the `result` of ACP's `session/new`
/// (`models.availableModels`). It differs per account; an id listed twice
/// is kept once, with the billing multiplier of either entry.
pub fn parse_copilot_models(session_new: &Value) -> Result<Vec<CliModel>, String> {
    let list = session_new
        .pointer("/models/availableModels")
        .and_then(Value::as_array)
        .ok_or("Copilot did not say which models are available")?;
    let text = |m: &Value, key: &str| m.get(key).and_then(Value::as_str).unwrap_or("").trim().to_string();
    let mut models: Vec<CliModel> = Vec::new();
    for m in list {
        let id = text(m, "modelId");
        if id.is_empty() || id.contains(char::is_whitespace) {
            continue;
        }
        let usage = m
            .pointer("/_meta/copilotUsage")
            .and_then(Value::as_str)
            .map(str::trim)
            .filter(|u| !u.is_empty())
            .map(|u| format!("{u} per request"))
            .unwrap_or_default();
        if let Some(seen) = models.iter_mut().find(|x| x.id == id) {
            if seen.description.is_empty() {
                seen.description = usage;
            }
            continue;
        }
        models.push(model(&id, &text(m, "name"), &usage));
    }
    non_empty(models, "Copilot")
}

fn non_empty(models: Vec<CliModel>, label: &str) -> Result<Vec<CliModel>, String> {
    if models.is_empty() {
        Err(format!("{label} returned no available model"))
    } else {
        Ok(models)
    }
}

/// JSON-RPC over a CLI's stdio, one message per line (Copilot's `--acp`):
/// sends `messages` in order and returns the `result` of the reply whose id
/// is `want`. The process is killed at the end either way.
pub(crate) async fn rpc(name: &str, args: &[&str], cwd: &Path, messages: &[Value], want: i64) -> Result<Value, String> {
    let mut cmd = cli(name, args)?;
    cmd.current_dir(cwd)
        .stdin(Stdio::piped())
        .stdout(Stdio::piped())
        .stderr(Stdio::piped());
    let mut child = cmd.spawn().map_err(|e| e.to_string())?;
    let (Some(mut stdin), Some(stdout), Some(mut stderr)) =
        (child.stdin.take(), child.stdout.take(), child.stderr.take())
    else {
        return Err("no stdio".into());
    };
    let talk = async {
        for msg in messages {
            stdin
                .write_all(format!("{msg}\n").as_bytes())
                .await
                .map_err(|e| e.to_string())?;
        }
        stdin.flush().await.map_err(|e| e.to_string())?;
        let mut lines = BufReader::new(stdout).lines();
        while let Some(line) = lines.next_line().await.map_err(|e| e.to_string())? {
            let Ok(msg) = serde_json::from_str::<Value>(&line) else { continue };
            let Some(id) = msg.get("id").and_then(Value::as_i64) else { continue };
            if msg.get("method").is_some() {
                continue; // a request from the CLI to its client: not answered
            }
            if let Some(err) = msg.get("error") {
                return Err(err
                    .get("message")
                    .and_then(Value::as_str)
                    .unwrap_or("protocol error")
                    .to_string());
            }
            if id == want {
                return Ok(msg.get("result").cloned().unwrap_or(Value::Null));
            }
        }
        // It left without answering (not logged in, an old version): stderr says why.
        let mut detail = String::new();
        let _ = tokio::time::timeout(Duration::from_secs(2), stderr.read_to_string(&mut detail)).await;
        let detail = detail.trim();
        Err(if detail.is_empty() { "the CLI ended without answering".into() } else { detail.to_string() })
    };
    let result = match tokio::time::timeout(TIMEOUT, talk).await {
        Err(_) => Err("timed out (30s)".to_string()),
        Ok(r) => r,
    };
    let _ = child.kill().await;
    result
}

async fn copilot_models() -> Result<Vec<CliModel>, String> {
    // A folder of its own: session/new loads the working folder's AGENTS.md and skills.
    let cwd = std::env::temp_dir().join("mhl-studio-copilot-acp");
    std::fs::create_dir_all(&cwd).map_err(|e| e.to_string())?;
    let messages = [
        json!({"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": {"protocolVersion": 1, "clientCapabilities": {}}}),
        json!({"jsonrpc": "2.0", "id": 2, "method": "session/new", "params": {"cwd": cwd, "mcpServers": []}}),
    ];
    let session = rpc("copilot", &["--acp"], &cwd, &messages, 2).await;
    // `auto` exists in every account: the picker stays useful and says why the list is short.
    Ok(session.and_then(|s| parse_copilot_models(&s)).unwrap_or_else(|e| {
        vec![model("auto", "Auto", &format!("Catalogue unavailable ({e})"))]
    }))
}

/// The models `agent`'s CLI offers.
#[tauri::command]
pub async fn agent_models(agent: String) -> Result<Vec<CliModel>, String> {
    match agent.as_str() {
        "claude" => Ok(claude_models()),
        "codex" => parse_codex_models(&cli_output("Codex", "codex", &["debug", "models"]).await?),
        "devin" => parse_devin_models(
            &cli_output("Devin", "devin", &["models", "list", "--format", "json"]).await?,
        ),
        "antigravity" => parse_antigravity_models(&cli_output("Antigravity", "agy", &["models"]).await?),
        "copilot" => copilot_models().await,
        other => Err(format!("unknown agent \"{other}\"")),
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn lists_only_agents_with_an_executable_on_path() {
        let dir = std::env::temp_dir().join(format!("mhl-studio-agents-{}", std::process::id()));
        let _ = std::fs::remove_dir_all(&dir);
        std::fs::create_dir_all(&dir).unwrap();
        for name in ["agy", "claude"] {
            let file = dir.join(if cfg!(windows) { format!("{name}.exe") } else { name.to_string() });
            std::fs::write(&file, "").unwrap();
            #[cfg(unix)]
            {
                use std::os::unix::fs::PermissionsExt;
                std::fs::set_permissions(&file, std::fs::Permissions::from_mode(0o755)).unwrap();
            }
        }
        assert_eq!(agents_in(dir.to_str().unwrap()), ["claude", "antigravity"]);
        assert!(agents_in("").is_empty());
        std::fs::remove_dir_all(&dir).unwrap();
    }

    #[test]
    fn devin_models_keep_their_family_and_price() {
        let data = br#"{"families":[{"family_label":"SWE","variants":[
            {"model_uid":"swe-1-6","label":"SWE 1.6","cost_summary":"$1 / $2"},
            {"model_uid":"","label":"skipped"},
            {"model_uid":"swe-2"}]}]}"#;
        let models = parse_devin_models(data).unwrap();
        assert_eq!(models.len(), 2);
        assert_eq!(models[0], CliModel { id: "swe-1-6".into(), label: "SWE 1.6".into(), description: "$1 / $2".into(), group: "SWE".into(), default_effort: String::new() });
        assert_eq!(models[1].label, "swe-2");
        assert!(parse_devin_models(br#"{"families":[]}"#).is_err());
    }

    #[test]
    fn codex_offers_only_listed_models_and_fails_on_another_shape() {
        let data = br#"{"models":[
            {"slug":"gpt-a","display_name":"GPT A","description":"fast","visibility":"list","default_reasoning_level":"medium"},
            {"slug":"gpt-hidden","visibility":"hide"},
            {"slug":"gpt-b","visibility":"list"}]}"#;
        let models = parse_codex_models(data).unwrap();
        assert_eq!(models.iter().map(|m| m.id.as_str()).collect::<Vec<_>>(), ["gpt-a", "gpt-b"]);
        assert_eq!(models[1].label, "gpt-b");
        assert_eq!((models[0].default_effort.as_str(), models[1].default_effort.as_str()), ("medium", ""));
        assert!(parse_codex_models(br#"{"other":1}"#).is_err());
        assert!(parse_codex_models(b"not json").is_err());
    }

    #[test]
    fn antigravity_reads_tabbed_lines_only() {
        let data = b"Fetching available models...\ngemini-flash-low\tGemini Flash (low)\nbad id\tX\ngemini-pro\t\n";
        let models = parse_antigravity_models(data).unwrap();
        assert_eq!(models.len(), 2);
        assert_eq!(models[0].label, "Gemini Flash (low)");
        assert_eq!(models[1].label, "gemini-pro");
        assert!(parse_antigravity_models(b"nothing here").is_err());
    }

    #[test]
    fn copilot_keeps_each_model_once_with_its_multiplier() {
        let session = json!({"models": {"availableModels": [
            {"modelId": "auto", "name": "Auto"},
            {"modelId": "gpt-x", "name": "GPT X"},
            {"modelId": "gpt-x", "_meta": {"copilotUsage": "1x"}},
            {"modelId": "bad id"}]}});
        let models = parse_copilot_models(&session).unwrap();
        assert_eq!(models.iter().map(|m| m.id.as_str()).collect::<Vec<_>>(), ["auto", "gpt-x"]);
        assert_eq!(models[1].description, "1x per request");
        assert!(parse_copilot_models(&json!({})).is_err());
    }

    #[tokio::test]
    async fn an_unknown_agent_is_an_error() {
        assert!(agent_models("gpt".into()).await.is_err());
        assert_eq!(agent_models("claude".into()).await.unwrap().len(), 4);
    }
}
