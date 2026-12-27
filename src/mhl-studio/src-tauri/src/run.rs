//! What a streamed `mhl run --format jsonl` shares: the table of running
//! processes, how one stdout line becomes a message for the webview (an
//! event as it is, anything else wrapped as `{"type":"stdout","text":...}`)
//! and cancelling. The chat's turns are the runs (`chat.rs`); a workflow is
//! executed for the user only through the MCP screen (`mcp.rs`).

use std::collections::HashMap;
use std::sync::atomic::AtomicU64;
use std::sync::{Arc, Mutex};

use serde_json::{json, Value};
use tauri::State;

#[derive(Default)]
pub struct Runs {
    pub(crate) next: AtomicU64,
    /// run id -> OS process id of its `mhl run`
    pub(crate) pids: Arc<Mutex<HashMap<u64, u32>>>,
}

/// Turns one stdout line into the message sent to the UI.
pub fn stdout_event(line: &str) -> Value {
    match serde_json::from_str::<Value>(line) {
        Ok(v) if v.get("type").and_then(Value::as_str).is_some() => v,
        _ => json!({ "type": "stdout", "text": line }),
    }
}

/// Cancels a run. Gracefully (SIGINT: mhl cancels at the step boundary and
/// saves a resumable checkpoint) unless `force`, which kills it outright.
#[tauri::command]
pub fn run_cancel(runs: State<'_, Runs>, id: u64, force: bool) -> Result<(), String> {
    let pid = *runs
        .pids
        .lock()
        .unwrap()
        .get(&id)
        .ok_or_else(|| format!("run {id} is not running"))?;
    signal(pid, force)
}

#[cfg(unix)]
fn signal(pid: u32, force: bool) -> Result<(), String> {
    let sig = if force { libc::SIGKILL } else { libc::SIGINT };
    // SAFETY: kill(2) with a pid we spawned and still track as running.
    if unsafe { libc::kill(pid as libc::pid_t, sig) } == 0 {
        Ok(())
    } else {
        Err(format!(
            "signalling mhl run (pid {pid}): {}",
            std::io::Error::last_os_error()
        ))
    }
}

#[cfg(windows)]
fn signal(pid: u32, _force: bool) -> Result<(), String> {
    // A console-less child cannot receive CTRL_BREAK, so Windows cancels by
    // terminating the process tree; resume re-runs the interrupted step.
    std::process::Command::new("taskkill")
        .args(["/PID", &pid.to_string(), "/T", "/F"])
        .status()
        .map_err(|e| format!("taskkill: {e}"))
        .map(|_| ())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn classifies_stdout_lines() {
        assert_eq!(
            stdout_event(r#"{"type":"step_start","step":"A"}"#)["step"],
            "A"
        );
        assert_eq!(stdout_event("plain text")["type"], "stdout");
        assert_eq!(stdout_event(r#"{"no":"type"}"#)["type"], "stdout");
    }
}
