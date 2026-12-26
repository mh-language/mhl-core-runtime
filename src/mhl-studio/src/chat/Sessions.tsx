// The left column: a new session, and the past ones grouped by the folder
// they worked in.
import { Folder, FolderOpen, LoaderCircle, Plus, Trash2 } from "lucide-react";
import { openFolder } from "../app/controller";
import { useStore } from "../app/store";
import { ICON } from "../lib/icons";
import { ago, baseName, groupByRoot } from "./model";
import { deleteSession, newSession, openSession, useChat } from "./store";

export function Sessions() {
  const sessions = useChat((s) => s.sessions);
  const activeId = useChat((s) => s.activeId);
  const running = useChat((s) => s.runSession);
  const root = useStore((s) => s.root);
  const groups = groupByRoot(sessions.filter((s) => s.messages.length > 0));
  return (
    <aside className="sessions" aria-label="Sessions">
      <button className="side-action" onClick={newSession}>
        <Plus {...ICON} /> New session
      </button>
      <button className="side-action" onClick={() => void openFolder()}>
        <FolderOpen {...ICON} /> Open folder…
      </button>
      <div className="side-head">Sessions</div>
      <div className="side-list">
        {groups.length === 0 && <p className="muted small pad">Your conversations appear here.</p>}
        {groups.map((g) => (
          <div key={g.root} className="side-group">
            <div className={`side-root ${g.root === root ? "current" : ""}`} title={g.root}>
              <Folder {...ICON} size={14} /> {baseName(g.root)}
            </div>
            {g.sessions.map((s) => (
              <div key={s.id} className={`side-item ${s.id === activeId && s.root === root ? "active" : ""}`}>
                <button className="side-open" onClick={() => void openSession(s.id)} title={s.title}>
                  <span className="side-title">{s.title}</span>
                  <span className="side-when muted">
                    {s.id === running ? <LoaderCircle {...ICON} size={12} className="spin" /> : ago(s.updated)}
                  </span>
                </button>
                {s.id !== running && (
                  <button className="side-delete" onClick={() => deleteSession(s.id)} title="Delete this session (the files it wrote stay)" aria-label={`Delete session ${s.title}`}>
                    <Trash2 {...ICON} size={13} />
                  </button>
                )}
              </div>
            ))}
          </div>
        ))}
      </div>
    </aside>
  );
}
