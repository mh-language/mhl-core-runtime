//! The studio's conversation: each message the user sends is one run of the
//! chat agent, an mhl program (`agent/chat.mh`, compiled into this binary)
//! executed by the vendored runtime:
//!
//! ```text
//! mhl run <cache>/agent/chat.mh --workflow Chat --format jsonl
//!     --input message=… --input repo=<folder> --input mhl=<sidecar>
//!     --input skills=<cache>/skills/<key>/.mhl/skills --input agent=codex
//!     --input scratch=<dir> --input live=<file> …
//! ```
//!
//! Nothing but that program decides what a turn does. This module only
//! prepares what it is given:
//!
//! - **the program**, written to the app's cache directory;
//! - **the skills**, the copy embedded in the vendored runtime, unpacked once
//!   per runtime build with `mhl init` (so they always match the language the
//!   agent writes);
//! - **a live file**, which the coding CLI's events are streamed into
//!   (`log:` of the agents in chat.mh) and which is followed here;
//! - **a scratch folder** of the turn's own, for what a CLI takes or leaves
//!   as files (Devin's prompt, configuration and trajectory), removed when
//!   the turn ends.
//!
//! Which CLI runs is the user's choice (`agents.rs` lists the installed
//! ones and their models); chat.mh maps it to an agent.
//!
//! The UI receives the run's own jsonl events (`step_start`, `result`, …),
//! one `{"type":"agent","event":…}` per line of the live file, and a final
//! `{"type":"exit","code":…}`. A turn is cancelled like any run
//! (`run_cancel`).

use std::path::{Path, PathBuf};
use std::sync::atomic::Ordering;
use std::sync::Arc;
use std::time::{Duration, UNIX_EPOCH};

use serde::Deserialize;
use serde_json::{json, Value};
use tauri::ipc::Channel;
use tauri::{AppHandle, Manager, State};
use tokio::io::{AsyncBufReadExt, AsyncReadExt, AsyncSeekExt, BufReader};
use tokio::sync::Notify;

use crate::run::{stdout_event, Runs};
use crate::sidecar;

/// The chat agent, as shipped with this build of the studio.
const CHAT_PROGRAM: &str = include_str!("../../agent/chat.mh");

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct ChatRequest {
    /// The folder the conversation works in.
    pub cwd: String,
    pub message: String,
    /// codex | claude | devin | antigravity | copilot (agents.rs `AGENTS`).
    pub agent: String,
    /// The CLI session the conversation continues; empty starts one.
    #[serde(default)]
    pub thread: String,
    #[serde(default)]
    pub model: String,
    #[serde(default)]
    pub effort: String,
    /// The earlier messages, as JSON `[{role, text}]`: what a CLI that
    /// cannot continue a session is told of the conversation.
    #[serde(default)]
    pub history: String,
}

/// The `mhl` arguments of one turn.
pub fn chat_args(
    req: &ChatRequest,
    program: &Path,
    state: &Path,
    mhl: &Path,
    skills: &Path,
    scratch: &Path,
    live: &Path,
) -> Vec<String> {
    let mut args = vec![
        "run".to_string(),
        program.display().to_string(),
        "--workflow".into(),
        "Chat".into(),
        "--format".into(),
        "jsonl".into(),
        "--state-dir".into(),
        state.display().to_string(),
    ];
    let mut input = |k: &str, v: String| {
        args.push("--input".into());
        args.push(format!("{k}={v}"));
    };
    input("message", req.message.clone());
    input("repo", req.cwd.clone());
    input("mhl", mhl.display().to_string());
    input("skills", skills.display().to_string());
    input("scratch", scratch.display().to_string());
    input("agent", req.agent.clone());
    input("live", live.display().to_string());
    for (k, v) in [
        ("thread", &req.thread),
        ("model", &req.model),
        ("effort", &req.effort),
        ("history", &req.history),
    ] {
        if !v.is_empty() {
            input(k, v.clone());
        }
    }
    args
}

/// Writes the chat program into `dir` (only when it differs) and returns its path.
pub fn install_program(dir: &Path) -> Result<PathBuf, String> {
    std::fs::create_dir_all(dir).map_err(|e| format!("creating {}: {e}", dir.display()))?;
    let path = dir.join("chat.mh");
    if std::fs::read_to_string(&path).ok().as_deref() != Some(CHAT_PROGRAM) {
        std::fs::write(&path, CHAT_PROGRAM).map_err(|e| format!("{}: {e}", path.display()))?;
    }
    Ok(path)
}

/// What tells one build of the runtime from another: its size and modification time.
fn runtime_key(mhl: &Path) -> String {
    let meta = std::fs::metadata(mhl).ok();
    let size = meta.as_ref().map(|m| m.len()).unwrap_or_default();
    let mtime = meta
        .and_then(|m| m.modified().ok())
        .and_then(|t| t.duration_since(UNIX_EPOCH).ok())
        .map(|d| d.as_secs())
        .unwrap_or_default();
    format!("{size:x}-{mtime:x}")
}

/// The folder of skills embedded in the runtime at `mhl`, unpacked under
/// `cache` the first time a build of it is seen: `mhl init` writes them to
/// `<dir>/.mhl/skills`, into a sibling directory renamed into place so a
/// half-written copy is never used.
pub async fn vendored_skills(cache: &Path, mhl: &Path) -> Result<PathBuf, String> {
    let root = cache.join("skills");
    let dir = root.join(runtime_key(mhl));
    let skills = dir.join(".mhl").join("skills");
    if skills.is_dir() {
        return Ok(skills);
    }
    std::fs::create_dir_all(&root).map_err(|e| format!("creating {}: {e}", root.display()))?;
    let tmp = root.join(format!("tmp-{}", std::process::id()));
    let _ = std::fs::remove_dir_all(&tmp);
    let out = tokio::process::Command::new(mhl)
        .arg("init")
        .arg(&tmp)
        .output()
        .await
        .map_err(|e| format!("unpacking the skills (mhl init): {e}"))?;
    if !out.status.success() {
        return Err(format!(
            "unpacking the skills (mhl init): {}",
            String::from_utf8_lossy(&out.stderr).trim()
        ));
    }
    // Older copies are of no use to this runtime.
    if let Ok(entries) = std::fs::read_dir(&root) {
        for e in entries.flatten() {
            if e.path() != tmp {
                let _ = std::fs::remove_dir_all(e.path());
            }
        }
    }
    std::fs::rename(&tmp, &dir).map_err(|e| format!("{}: {e}", dir.display()))?;
    Ok(skills)
}

/// The complete lines in `buf`, removed from it; a trailing fragment stays.
pub fn take_lines(buf: &mut Vec<u8>) -> Vec<String> {
    let Some(end) = buf.iter().rposition(|b| *b == b'\n') else {
        return Vec::new();
    };
    let done: Vec<u8> = buf.drain(..=end).collect();
    String::from_utf8_lossy(&done)
        .lines()
        .filter(|l| !l.trim().is_empty())
        .map(str::to_string)
        .collect()
}

/// One line of the live file, as sent to the UI.
pub fn agent_event(line: &str) -> Value {
    match serde_json::from_str::<Value>(line) {
        Ok(v) if v.is_object() => json!({ "type": "agent", "event": v }),
        _ => json!({ "type": "agent", "text": line }),
    }
}

/// Follows `path` as it grows, sending each complete line; returns after a
/// last read once `done` is notified. A file that is not there yet (the
/// agent has not started) is simply waited for. Claude Code's account limits
/// only come inside a call (`rate_limit_event`): the last one is kept in
/// `limits`, which the agent panel reads (limits.rs).
async fn follow(path: PathBuf, limits: PathBuf, channel: Channel<Value>, done: Arc<Notify>) {
    let mut offset = 0u64;
    let mut buf = Vec::new();
    let mut last = false;
    loop {
        if let Ok(mut f) = tokio::fs::File::open(&path).await {
            let len = f.metadata().await.map(|m| m.len()).unwrap_or(0);
            // Truncated (a retry with log_mode "truncate"): start over.
            if len < offset {
                offset = 0;
                buf.clear();
            }
            if len > offset && f.seek(std::io::SeekFrom::Start(offset)).await.is_ok() {
                let mut chunk = Vec::new();
                if let Ok(n) = f.read_to_end(&mut chunk).await {
                    offset += n as u64;
                    buf.extend_from_slice(&chunk);
                    for line in take_lines(&mut buf) {
                        if crate::limits::is_claude_limits(&line) {
                            crate::limits::keep_claude_limits(&limits, &line);
                        }
                        let _ = channel.send(agent_event(&line));
                    }
                }
            }
        }
        if last {
            return;
        }
        tokio::select! {
            _ = done.notified() => last = true,
            _ = tokio::time::sleep(Duration::from_millis(120)) => {}
        }
    }
}

/// Starts one turn of the conversation and returns its run id; events
/// stream on `on_event`.
#[tauri::command]
pub async fn chat_start(
    app: AppHandle,
    runs: State<'_, Runs>,
    request: ChatRequest,
    on_event: Channel<Value>,
) -> Result<u64, String> {
    let cache = app
        .path()
        .app_cache_dir()
        .map_err(|e| format!("locating the cache directory: {e}"))?;
    let mhl = sidecar::mhl_path()?;
    let program = install_program(&cache.join("agent"))?;
    let skills = vendored_skills(&cache, &mhl).await?;
    let live_dir = cache.join("live");
    std::fs::create_dir_all(&live_dir).map_err(|e| format!("{}: {e}", live_dir.display()))?;
    let id = runs.next.fetch_add(1, Ordering::Relaxed) + 1;
    let live = live_dir.join(format!("{}-{id}.jsonl", std::process::id()));
    let _ = std::fs::remove_file(&live);
    let scratch = cache
        .join("turns")
        .join(format!("{}-{id}", std::process::id()));
    std::fs::create_dir_all(&scratch).map_err(|e| format!("{}: {e}", scratch.display()))?;

    let args = chat_args(
        &request,
        &program,
        &cache.join("state"),
        &mhl,
        &skills,
        &scratch,
        &live,
    );
    let mut cmd = sidecar::command(args)?;
    cmd.current_dir(&request.cwd);
    let mut child = cmd.spawn().map_err(|e| format!("starting the chat agent: {e}"))?;
    if let Some(pid) = child.id() {
        runs.pids.lock().unwrap().insert(id, pid);
    }
    let stdout = child.stdout.take().ok_or("chat: no stdout")?;
    let stderr = child.stderr.take().ok_or("chat: no stderr")?;

    let err_channel = on_event.clone();
    let err_task = tauri::async_runtime::spawn(async move {
        let mut lines = BufReader::new(stderr).lines();
        while let Ok(Some(line)) = lines.next_line().await {
            let _ = err_channel.send(json!({ "type": "stderr", "text": line }));
        }
    });

    let done = Arc::new(Notify::new());
    let follow_task = tauri::async_runtime::spawn(follow(
        live.clone(),
        cache.join(crate::limits::CLAUDE_LIMITS_FILE),
        on_event.clone(),
        Arc::clone(&done),
    ));

    let pids = Arc::clone(&runs.pids);
    tauri::async_runtime::spawn(async move {
        let mut lines = BufReader::new(stdout).lines();
        let mut result = None;
        while let Ok(Some(line)) = lines.next_line().await {
            let ev = stdout_event(&line);
            // The result is held back until the agent's last events are in.
            if ev.get("type").and_then(Value::as_str) == Some("result") {
                result = Some(ev);
            } else {
                let _ = on_event.send(ev);
            }
        }
        let _ = err_task.await;
        let code = child.wait().await.ok().and_then(|s| s.code());
        // notify_one keeps a permit: the follower sees it even mid-read.
        done.notify_one();
        let _ = follow_task.await;
        let _ = std::fs::remove_file(&live);
        let _ = std::fs::remove_dir_all(&scratch);
        pids.lock().unwrap().remove(&id);
        if let Some(ev) = result {
            let _ = on_event.send(ev);
        }
        let _ = on_event.send(json!({ "type": "exit", "code": code }));
    });
    Ok(id)
}

#[cfg(test)]
mod tests {
    use super::*;

    fn request() -> ChatRequest {
        ChatRequest {
            cwd: "/work".into(),
            message: "a = b\nsecond line".into(),
            agent: "codex".into(),
            thread: String::new(),
            model: String::new(),
            effort: "high".into(),
            history: String::new(),
        }
    }

    #[test]
    fn builds_the_turn_arguments() {
        let args = chat_args(
            &request(),
            Path::new("/c/agent/chat.mh"),
            Path::new("/c/state"),
            Path::new("/app/mhl"),
            Path::new("/c/skills"),
            Path::new("/c/turns/1"),
            Path::new("/c/live/1.jsonl"),
        );
        assert_eq!(
            args[..8],
            [
                "run",
                "/c/agent/chat.mh",
                "--workflow",
                "Chat",
                "--format",
                "jsonl",
                "--state-dir",
                "/c/state"
            ]
        );
        let inputs: Vec<&str> = args[8..]
            .chunks(2)
            .map(|p| {
                assert_eq!(p[0], "--input");
                p[1].as_str()
            })
            .collect();
        assert_eq!(
            inputs,
            [
                "message=a = b\nsecond line",
                "repo=/work",
                "mhl=/app/mhl",
                "skills=/c/skills",
                "scratch=/c/turns/1",
                "agent=codex",
                "live=/c/live/1.jsonl",
                "effort=high"
            ]
        );
    }

    #[test]
    fn installs_the_program_once() {
        let dir = std::env::temp_dir().join(format!("mhl-studio-chat-{}", std::process::id()));
        let _ = std::fs::remove_dir_all(&dir);
        let path = install_program(&dir).unwrap();
        assert_eq!(std::fs::read_to_string(&path).unwrap(), CHAT_PROGRAM);
        std::fs::write(&path, "stale").unwrap();
        install_program(&dir).unwrap();
        assert_eq!(std::fs::read_to_string(&path).unwrap(), CHAT_PROGRAM);
        std::fs::remove_dir_all(&dir).unwrap();
    }

    #[test]
    fn takes_only_complete_lines() {
        let mut buf = b"{\"a\":1}\n\n{\"b\":".to_vec();
        assert_eq!(take_lines(&mut buf), ["{\"a\":1}"]);
        assert_eq!(buf, b"{\"b\":");
        buf.extend_from_slice(b"2}\n");
        assert_eq!(take_lines(&mut buf), ["{\"b\":2}"]);
        assert!(take_lines(&mut buf).is_empty());
    }

    #[test]
    fn wraps_live_lines() {
        assert_eq!(agent_event(r#"{"type":"result"}"#)["event"]["type"], "result");
        assert_eq!(agent_event("plain")["text"], "plain");
    }
}
