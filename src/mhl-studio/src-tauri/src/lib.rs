//! mhl studio backend: a thin layer between the webview and the vendored `mhl`
//! binary. Every language decision — parsing, linting, the workflow graph,
//! execution — is made by `mhl` itself (`graph`, `run --format jsonl`,
//! `run --dry-run`, `lsp`, `serve mcp`); this crate only spawns it, pipes data and
//! streams events back to the UI.

mod agents;
mod chat;
mod limits;
mod lsp;
mod mcp;
mod mhl;
mod run;
mod shellenv;
mod sidecar;
mod workspace;

pub fn run() {
    // Before anything spawns: the agent CLIs live on the user's shell PATH,
    // and their API keys are exported there (.zshrc), not in a Dock app's env.
    shellenv::import_login_env();
    tauri::Builder::default()
        .plugin(tauri_plugin_dialog::init())
        .manage(run::Runs::default())
        .manage(lsp::Lsp::default())
        .manage(mcp::Mcp::default())
        .invoke_handler(tauri::generate_handler![
            workspace::list_files,
            workspace::read_file,
            workspace::write_file,
            workspace::create_file,
            workspace::create_dir,
            workspace::rename_path,
            workspace::delete_path,
            mhl::mhl_version,
            mhl::graph,
            mhl::evaluate,
            mhl::extension_install,
            mhl::extension_catalog,
            run::run_cancel,
            chat::chat_start,
            agents::installed_agents,
            agents::agent_models,
            limits::agent_limits,
            lsp::lsp_start,
            lsp::lsp_send,
            lsp::lsp_stop,
            mcp::mcp_start,
            mcp::mcp_send,
            mcp::mcp_http,
            mcp::mcp_stop,
            shellenv::find_clis,
        ])
        .run(tauri::generate_context!())
        .expect("error while running mhl studio");
}
