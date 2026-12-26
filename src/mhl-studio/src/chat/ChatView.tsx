// The conversation: the thread of messages and the composer under it. With
// no message yet, the composer sits in the middle of the page under a
// greeting, and moves to the bottom once the conversation starts.
import { useLayoutEffect, useRef, useState } from "react";
import { ArrowUp, ChevronDown, ChevronRight, CircleAlert, Check, FileText, Folder, LoaderCircle, PanelRight, Pencil, Search, Square, SquareTerminal, Wrench, type LucideIcon } from "lucide-react";
import { openFolder } from "../app/controller";
import { useStore } from "../app/store";
import { ICON } from "../lib/icons";
import { Markdown } from "./Markdown";
import { AgentPicker } from "./AgentPicker";
import { baseName, phaseLabel, type Activity, type ActivityKind, type Message } from "./model";
import { activeSession, cancel, send, setPreview, useChat } from "./store";

const KIND_ICON: Record<ActivityKind, LucideIcon> = { read: FileText, edit: Pencil, run: SquareTerminal, search: Search, other: Wrench };

function ActivityRow({ a }: { a: Activity }) {
  const Icon = KIND_ICON[a.kind];
  return (
    <li className={`act ${a.done ? "done" : "live"}`}>
      {a.done ? <Icon {...ICON} size={13} /> : <LoaderCircle {...ICON} size={13} className="spin" />}
      <span className="act-verb">{a.verb}</span>
      <span className="act-target mono" title={a.path ?? a.target}>
        {a.target}
      </span>
    </li>
  );
}

/** What the agent did: every step while it works, folded into one line once it is done. */
function Activities({ msg }: { msg: Message }) {
  const running = msg.status === "running";
  const [open, setOpen] = useState(false);
  const list = msg.activities;
  if (!list.length) return null;
  if (running) {
    const tail = list.slice(-5);
    return (
      <ul className="acts">
        {list.length > tail.length && <li className="act more muted">{list.length - tail.length} earlier steps</li>}
        {tail.map((a) => (
          <ActivityRow key={a.id} a={a} />
        ))}
      </ul>
    );
  }
  const edits = new Set(list.filter((a) => a.kind === "edit" && a.path).map((a) => a.path)).size;
  return (
    <div className="acts-done">
      <button className="acts-toggle" onClick={() => setOpen(!open)} aria-expanded={open}>
        {open ? <ChevronDown {...ICON} size={13} /> : <ChevronRight {...ICON} size={13} />}
        {list.length} step{list.length > 1 ? "s" : ""}
        {edits > 0 && ` · ${edits} file${edits > 1 ? "s" : ""} changed`}
      </button>
      {open && (
        <ul className="acts">
          {list.map((a) => (
            <ActivityRow key={a.id} a={a} />
          ))}
        </ul>
      )}
    </div>
  );
}

function Reply({ msg }: { msg: Message }) {
  const running = msg.status === "running";
  return (
    <div className="msg assistant">
      <Activities msg={msg} />
      {msg.text && <Markdown text={msg.text} />}
      {running && (
        <div className="msg-status">
          <LoaderCircle {...ICON} size={14} className="spin" />
          {phaseLabel(msg.phase)}…
        </div>
      )}
      {msg.status === "cancelled" && <div className="msg-note muted">Stopped.</div>}
      {msg.status === "failed" && (
        <div className="msg-error" role="alert">
          <CircleAlert {...ICON} size={14} />
          <pre>{msg.error}</pre>
        </div>
      )}
      {msg.problems && (
        <details className="msg-problems">
          <summary>
            <CircleAlert {...ICON} size={14} /> mhl lint still reports problems
          </summary>
          <pre className="mono">{msg.problems}</pre>
        </details>
      )}
      {msg.status === "done" && !msg.problems && msg.activities.some((a) => a.kind === "edit") && (
        <div className="msg-note good">
          <Check {...ICON} size={13} /> mhl lint: no problems
        </div>
      )}
    </div>
  );
}

function Thread({ messages }: { messages: Message[] }) {
  const ref = useRef<HTMLDivElement>(null);
  // Stay at the bottom while the reply grows, unless the user scrolled up.
  const pinned = useRef(true);
  useLayoutEffect(() => {
    const el = ref.current;
    if (el && pinned.current) el.scrollTop = el.scrollHeight;
  }, [messages]);
  return (
    <div
      className="thread"
      ref={ref}
      onScroll={(e) => {
        const el = e.currentTarget;
        pinned.current = el.scrollHeight - el.scrollTop - el.clientHeight < 60;
      }}
    >
      <div className="thread-col">
        {messages.map((m) =>
          m.role === "user" ? (
            <div key={m.id} className="msg user">
              {m.text}
            </div>
          ) : (
            <Reply key={m.id} msg={m} />
          ),
        )}
      </div>
    </div>
  );
}

function Composer({ autoFocus }: { autoFocus?: boolean }) {
  const [text, setText] = useState("");
  const busy = useChat((s) => s.runSession !== null);
  const cancelling = useChat((s) => s.cancelling);
  const root = useStore((s) => s.root);
  const area = useRef<HTMLTextAreaElement>(null);

  useLayoutEffect(() => {
    const el = area.current;
    if (!el) return;
    el.style.height = "auto";
    el.style.height = `${Math.min(el.scrollHeight, 220)}px`;
  }, [text]);

  const submit = async () => {
    const sent = text;
    if (!sent.trim() || busy) return;
    setText("");
    if (!(await send(sent))) setText(sent);
  };

  return (
    <div className="composer">
      <textarea
        ref={area}
        rows={2}
        autoFocus={autoFocus}
        placeholder={root ? "Describe the workflow you want, or what to change" : "Describe the workflow you want — you will pick a folder first"}
        aria-label="Message"
        value={text}
        onChange={(e) => setText(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing) {
            e.preventDefault();
            void submit();
          }
        }}
      />
      <div className="composer-bar">
        <button className="chip" onClick={() => void openFolder()} title={root ?? "Pick the folder the agent works in"}>
          <Folder {...ICON} size={13} />
          <span className="chip-text">{root ? baseName(root) : "Open a folder"}</span>
        </button>
        <AgentPicker />
        <span className="spacer" />
        {busy ? (
          <button className="send stop" onClick={() => void cancel()} title={cancelling ? "Stopping… click again to force" : "Stop"} aria-label="Stop">
            <Square {...ICON} size={13} />
          </button>
        ) : (
          <button className="send" disabled={!text.trim()} onClick={() => void submit()} title="Send (Enter)" aria-label="Send">
            <ArrowUp {...ICON} size={16} />
          </button>
        )}
      </div>
    </div>
  );
}

export function ChatView() {
  const session = useChat((s) => activeSession(s));
  const previewOpen = useChat((s) => s.previewOpen);
  const root = useStore((s) => s.root);
  // A session of another folder is not this folder's conversation.
  const messages = session && session.root === root ? session.messages : [];
  const empty = messages.length === 0;
  return (
    <section className={`chat ${empty ? "empty" : ""}`} aria-label="Conversation">
      {!previewOpen && root && (
        <button className="tb-btn chat-preview-open" onClick={() => setPreview({ previewOpen: true })} title="Show the workflow preview" aria-label="Show preview">
          <PanelRight {...ICON} />
        </button>
      )}
      {empty ? (
        <div className="chat-hero">
          <h1>What are we building?</h1>
          <Composer autoFocus />
          <p className="muted small">The agent writes mhl in your folder with the bundled runtime and skills, and the flow is drawn beside the conversation.</p>
        </div>
      ) : (
        <>
          <Thread messages={messages} />
          <div className="composer-dock">
            <Composer />
          </div>
        </>
      )}
    </section>
  );
}
