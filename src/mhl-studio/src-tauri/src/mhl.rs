//! One-shot `mhl` invocations that return a JSON document: the workflow
//! graph of an editor buffer (`mhl graph --stdin`) and the static plan of a
//! run (`mhl run --dry-run --format json`).

use std::path::Path;

use serde_json::Value;
use tokio::io::AsyncWriteExt;

use crate::sidecar;

#[tauri::command]
pub async fn mhl_version() -> Result<String, String> {
    let out = sidecar::command(["version"])?
        .output()
        .await
        .map_err(|e| format!("running mhl version: {e}"))?;
    Ok(String::from_utf8_lossy(&out.stdout).trim().to_string())
}

/// The control-flow graph of `source`, an editor buffer for the file at
/// `path` (which need not be saved; imports resolve relative to it). With
/// `merged`, each `partial` workflow is shown whole (`mhl graph --merged`),
/// its fragments taken from `root`'s import closure when given.
#[tauri::command]
pub async fn graph(
    path: String,
    source: String,
    merged: Option<bool>,
    root: Option<String>,
) -> Result<Value, String> {
    let mut args = vec!["graph".to_string(), path.clone(), "--stdin".to_string()];
    if merged.unwrap_or(false) {
        args.push("--merged".into());
        if let Some(root) = root {
            args.push("--root".into());
            args.push(root);
        }
    }
    let mut cmd = sidecar::command(args)?;
    if let Some(dir) = Path::new(&path).parent().filter(|d| d.is_dir()) {
        cmd.current_dir(dir);
    }
    let mut child = cmd
        .spawn()
        .map_err(|e| format!("starting mhl graph: {e}"))?;
    let mut stdin = child.stdin.take().ok_or("mhl graph: no stdin")?;
    stdin
        .write_all(source.as_bytes())
        .await
        .map_err(|e| format!("mhl graph: writing source: {e}"))?;
    drop(stdin);
    let out = child
        .wait_with_output()
        .await
        .map_err(|e| format!("mhl graph: {e}"))?;
    if !out.status.success() {
        return Err(format!(
            "mhl graph failed: {}",
            String::from_utf8_lossy(&out.stderr).trim()
        ));
    }
    serde_json::from_slice(&out.stdout).map_err(|e| format!("mhl graph: bad JSON: {e}"))
}

/// An extension id as the runtime's official list writes them (`mhl.mcp`,
/// `mhl.state.postgres`): what `extension_install` accepts, so nothing but an
/// id reaches the command line.
pub fn is_extension_id(id: &str) -> bool {
    !id.is_empty()
        && id.len() <= 64
        && id.starts_with(|c: char| c.is_ascii_lowercase())
        && id
            .chars()
            .all(|c| c.is_ascii_lowercase() || c.is_ascii_digit() || matches!(c, '.' | '-' | '_'))
}

/// What the project at `cwd` can use and has: `mhl extension list --format
/// json` of the vendored runtime — each installed extension with the kinds
/// it serves, their properties and methods, and the runtime's official list.
#[tauri::command]
pub async fn extension_catalog(cwd: String) -> Result<Value, String> {
    let mut cmd = sidecar::command(["extension", "list", "--format", "json"])?;
    cmd.current_dir(&cwd).stdin(std::process::Stdio::null());
    let out = cmd.output().await.map_err(|e| format!("mhl extension list: {e}"))?;
    if !out.status.success() {
        return Err(format!(
            "mhl extension list failed: {}",
            String::from_utf8_lossy(&out.stderr).trim()
        ));
    }
    serde_json::from_slice(&out.stdout).map_err(|e| format!("mhl extension list: bad JSON: {e}"))
}

/// Installs package `id` into the project at `cwd` with the vendored runtime
/// (`mhl extension install <id>`: the archive the runtime's official list
/// pins, checked against its hash, unpacked under the project and recorded
/// in its lock). Returns what the command printed; a failure is its message.
#[tauri::command]
pub async fn extension_install(cwd: String, id: String) -> Result<String, String> {
    if !is_extension_id(&id) {
        return Err(format!("\"{id}\" is not an extension id"));
    }
    let mut cmd = sidecar::command(["extension", "install", id.as_str()])?;
    cmd.current_dir(&cwd).stdin(std::process::Stdio::null());
    let run = tokio::time::timeout(std::time::Duration::from_secs(300), cmd.output());
    let out = match run.await {
        Err(_) => return Err(format!("installing {id}: timed out (5 min)")),
        Ok(Err(e)) => return Err(format!("installing {id}: {e}")),
        Ok(Ok(out)) => out,
    };
    let text = |b: &[u8]| String::from_utf8_lossy(b).trim().to_string();
    if !out.status.success() {
        let detail = text(&out.stderr);
        return Err(if detail.is_empty() { format!("installing {id} failed ({})", out.status) } else { detail });
    }
    Ok([text(&out.stdout), text(&out.stderr)]
        .into_iter()
        .filter(|s| !s.is_empty())
        .collect::<Vec<_>>()
        .join("\n"))
}

/// Evaluates `expr` — e.g. a tool method call, `Paths.root("a")` — against
/// the declarations of the saved file at `path`, run from `cwd`, and returns
/// `mhl run --format json`'s result document (its `vars.result` holds the
/// value; `error` the failure).
///
/// The language has no "evaluate an expression" command, so this writes a
/// throwaway program that imports the whole file and runs one step:
///
/// ```text
/// import "<path, relative to the temp file>"
/// workflow __mhl_studio_eval { var result ... step call { ... } }
/// ```
///
/// in a fresh temp directory (imports only resolve relative paths, hence the
/// relative import), run from `cwd` with `--state-dir` set to that temp
/// directory, so the checkpoint every run keeps is never written to `cwd`.
#[tauri::command]
pub async fn evaluate(cwd: String, path: String, expr: String) -> Result<Value, String> {
    let target = std::fs::canonicalize(&path).map_err(|e| format!("{path}: {e}"))?;
    let dir = std::env::temp_dir().join(format!(
        "mhl-studio-eval-{}-{}",
        std::process::id(),
        std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .map(|d| d.as_nanos())
            .unwrap_or_default()
    ));
    std::fs::create_dir_all(&dir).map_err(|e| format!("creating {}: {e}", dir.display()))?;
    let _cleanup = RemoveOnDrop(dir.clone());
    let tmp_dir = std::fs::canonicalize(&dir).map_err(|e| format!("{}: {e}", dir.display()))?;
    // A file on another drive (Windows) has no relative path from the temp
    // dir: evaluate next to it instead.
    let (program, import) = match relative_path(&tmp_dir, &target) {
        Some(rel) => (tmp_dir.join("eval.mh"), rel),
        None => {
            let parent = target.parent().ok_or("file has no parent directory")?;
            let name = target
                .file_name()
                .ok_or("file has no name")?
                .to_string_lossy()
                .to_string();
            (
                parent.join(format!(".mhl-studio-eval-{}.mh", std::process::id())),
                name,
            )
        }
    };
    let _cleanup_program = RemoveOnDrop(program.clone());
    std::fs::write(&program, eval_program(&import, &expr))
        .map_err(|e| format!("writing {}: {e}", program.display()))?;

    let program_arg = program.to_string_lossy().to_string();
    // Every run is checkpointed, and a failed call leaves its resume point:
    // keep that state in the throwaway dir, never in the workspace's .mhl.
    let state_arg = tmp_dir.to_string_lossy().to_string();
    let mut cmd = sidecar::command([
        "run",
        program_arg.as_str(),
        "--workflow",
        EVAL_WORKFLOW,
        "--format",
        "json",
        "--state-dir",
        state_arg.as_str(),
    ])?;
    cmd.current_dir(&cwd);
    let out = tokio::time::timeout(std::time::Duration::from_secs(120), cmd.output())
        .await
        .map_err(|_| "the call did not finish within 2 minutes".to_string())?
        .map_err(|e| format!("running mhl: {e}"))?;
    serde_json::from_slice(&out.stdout).map_err(|_| {
        format!(
            "mhl: {}",
            String::from_utf8_lossy(&out.stderr)
                .trim()
                .trim_start_matches("mhl: ")
        )
    })
}

const EVAL_WORKFLOW: &str = "__mhl_studio_eval";

fn eval_program(import: &str, expr: &str) -> String {
    let path = serde_json::to_string(import).unwrap_or_default();
    format!(
        "import {path}\n\nworkflow {EVAL_WORKFLOW} {{\n    var result = null\n    step call {{\n        self.result = {expr}\n    }}\n}}\n"
    )
}

/// `to` relative to directory `from`, with `/` separators, or None when they
/// share no root (different Windows drives).
fn relative_path(from: &Path, to: &Path) -> Option<String> {
    use std::path::Component;
    let a: Vec<Component> = from.components().collect();
    let b: Vec<Component> = to.components().collect();
    if a.first() != b.first() {
        return None;
    }
    let common = a.iter().zip(&b).take_while(|(x, y)| x == y).count();
    let mut parts: Vec<String> = vec!["..".into(); a.len() - common];
    parts.extend(
        b[common..]
            .iter()
            .map(|c| c.as_os_str().to_string_lossy().to_string()),
    );
    Some(parts.join("/"))
}

struct RemoveOnDrop(std::path::PathBuf);

impl Drop for RemoveOnDrop {
    fn drop(&mut self) {
        if self.0.is_dir() {
            let _ = std::fs::remove_dir_all(&self.0);
        } else {
            let _ = std::fs::remove_file(&self.0);
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn relative_paths() {
        assert_eq!(
            relative_path(Path::new("/tmp/x/eval"), Path::new("/Users/me/flows/a.mh")).as_deref(),
            Some("../../../Users/me/flows/a.mh")
        );
        assert_eq!(
            relative_path(Path::new("/a/b"), Path::new("/a/b/c.mh")).as_deref(),
            Some("c.mh")
        );
    }

    /// Runs `evaluate` against the vendored binary (skipped before `npm run sidecar`).
    #[tokio::test]
    async fn evaluates_a_tool_method_without_touching_the_workspace() {
        let bin = std::fs::read_dir(concat!(env!("CARGO_MANIFEST_DIR"), "/binaries"))
            .ok()
            .and_then(|d| {
                d.flatten().map(|e| e.path()).find(|p| {
                    p.file_name()
                        .is_some_and(|n| n.to_string_lossy().starts_with("mhl-"))
                })
            });
        let Some(bin) = bin else { return };
        if std::env::var_os("MHL_STUDIO_SIDECAR").is_none() {
            // SAFETY: no other test reads or writes the environment concurrently.
            unsafe { std::env::set_var("MHL_STUDIO_SIDECAR", &bin) };
        }
        let ws = std::env::temp_dir().join(format!("mhl-studio-eval-test-{}", std::process::id()));
        std::fs::create_dir_all(&ws).unwrap();
        let file = ws.join("lib.mh");
        std::fs::write(&file, "tool T {\n    twice(x: number, k: number = 2): number -> x * k\n    boom() -> fail(\"nope\")\n}\n").unwrap();
        let (cwd, path) = (
            ws.to_string_lossy().to_string(),
            file.to_string_lossy().to_string(),
        );

        let ok = evaluate(cwd.clone(), path.clone(), "T.twice(21)".into())
            .await
            .unwrap();
        assert_eq!(ok["ok"], true, "{ok}");
        assert_eq!(ok["vars"]["result"], 42);
        let failed = evaluate(cwd, path, "T.boom()".into()).await.unwrap();
        assert_eq!(failed["ok"], false);
        assert!(
            failed["error"].as_str().unwrap().contains("nope"),
            "{failed}"
        );

        let left: Vec<_> = std::fs::read_dir(&ws)
            .unwrap()
            .flatten()
            .map(|e| e.file_name())
            .collect();
        assert_eq!(
            left,
            vec![std::ffi::OsString::from("lib.mh")],
            "evaluate wrote into the workspace"
        );
        std::fs::remove_dir_all(&ws).unwrap();
    }

    #[test]
    fn program_quotes_the_import() {
        let p = eval_program("../dir \"q\"/a.mh", "T.m(1)");
        assert!(p.starts_with("import \"../dir \\\"q\\\"/a.mh\"\n"));
        assert!(p.contains("self.result = T.m(1)"));
        assert!(!p.contains("checkpoint"), "the block is deprecated and ignored");
    }

    #[test]
    fn only_an_extension_id_is_installed() {
        for id in ["mhl.mcp", "mhl.state.postgres", "mhl.rag.sqlite-vec", "acme_tools"] {
            assert!(is_extension_id(id), "{id}");
        }
        for id in ["", "--force", "mhl.mcp --allow-unofficial", "https://x/y.tar.gz", "../x", "Mhl.mcp", "1abc"] {
            assert!(!is_extension_id(id), "{id}");
        }
    }
}
