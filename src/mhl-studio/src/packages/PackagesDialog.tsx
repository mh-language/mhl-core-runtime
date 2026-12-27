// The Packages dialog: what the project can use and what it has, as the
// bundled runtime reports it (`mhl extension list --format json`).
//
// Left, the packages: the project's first, then the official ones it lacks,
// searchable. Right, the one picked: what it is, where the project's files
// already declare it, what it can do — and, to put it to use, a form of its
// properties beside the declaration being written.
import { useCallback, useEffect, useMemo, useState } from "react";
import { Activity, ArrowLeft, Bot, Check, ChevronRight, CircleAlert, Database, Download, FileCode2, HardDrive, LoaderCircle, Package, Plug, Plus, Search, Sparkles, X, type LucideIcon } from "lucide-react";
import { api, errorText } from "../lib/api";
import { ICON } from "../lib/icons";
import { declareExtension, installPackage, openFile } from "../app/controller";
import { isMh, set, useStore, type LibraryFile } from "../app/store";
import {
  docOf,
  fieldKind,
  firstSentence,
  groupOf,
  initialField,
  KIND_LABEL,
  matchesQuery,
  nameProblem,
  packageRows,
  propertyGroups,
  renderDeclaration,
  suggestName,
  UNDECLARED,
  valueSummary,
  type Catalog,
  type DeclarationSpec,
  type FieldMode,
  type FieldValue,
  type PackageRow,
  type PropertySpec,
} from "./model";
import "./packages.css";

const NEW_FILE = "extensions.mh";

const KIND_ICON: Record<string, LucideIcon> = { mcp: Plug, a2a: Bot, model: Sparkles, data: Database, rag: Search, state: HardDrive, telemetry: Activity };

function KindIcon({ kinds, size = 16, large }: { kinds: string[]; size?: number; large?: boolean }) {
  const Icon = KIND_ICON[kinds[0]] ?? Package;
  return (
    <span className={`pk-icon ${large ? "large" : ""} k-${KIND_ICON[kinds[0]] ? kinds[0] : "other"}`}>
      <Icon {...ICON} size={size} />
    </span>
  );
}

/** The project's own files: what a package unpacks under `.mhl/` is not one of them. */
const ownFile = (rel: string) => isMh(rel) && !rel.startsWith(".mhl/");

const PLACEHOLDER: Record<string, string> = {
  list: "One per line",
  map: "Key = value, one per line\nToken = env:API_TOKEN reads it from the environment",
  duration: "30s, 2m, 1h",
  number: "A number",
};

const MODE_LABEL: Record<FieldMode, string> = { value: "Value", env: "Env variable", expr: "Expression" };

/** One property: a line while closed, its editor when open. */
function PropertyCard({ p, value, error, open, onToggle, onChange }: { p: PropertySpec; value: FieldValue; error?: string; open: boolean; onToggle: () => void; onChange: (v: FieldValue) => void }) {
  const kind = fieldKind(p);
  const id = `pkg-field-${p.name}`;
  const summary = valueSummary(p, value);
  const secret = p.sensitive || !!p.sensitive_keys?.length;
  const modes: FieldMode[] = kind === "expr" ? ["expr"] : kind === "string" ? ["value", "env", "expr"] : ["value", "expr"];
  const text = (v: string) => onChange({ ...value, text: v });
  const doc = docOf(p);
  const head = (
    <span className="pk-prop-top">
      <b className="mono">{p.name}</b>
      <span className="pk-type mono">{p.type}</span>
      {p.required && <span className="pk-required">required</span>}
      {secret && (
        <span className="pk-secret" title={p.sensitive ? "A credential: read it from the environment, never write it in the file" : `Credentials under ${p.sensitive_keys!.join(", ")}: read them from the environment (env:NAME)`}>
          secret
        </span>
      )}
      <span className="spacer" />
      {summary ? <span className="pk-value mono">{summary}</span> : !open && <span className="pk-unset">not set</span>}
    </span>
  );
  if (!open) {
    return (
      <button type="button" className={`pk-prop ${summary ? "set" : ""} ${error ? "bad" : ""}`} onClick={onToggle} aria-expanded={false}>
        {head}
        {error && error !== "required" ? <span className="pk-error">{error}</span> : doc && !summary && <span className="pk-prop-doc">{doc}</span>}
      </button>
    );
  }
  let control: React.ReactNode;
  if (value.mode === "env") {
    control = <input id={id} autoFocus className="mono" spellCheck={false} value={value.text} placeholder="VARIABLE_NAME" onChange={(e) => text(e.target.value)} />;
  } else if (value.mode === "expr") {
    control = <input id={id} autoFocus className="mono" spellCheck={false} value={value.text} placeholder="An mhl expression" onChange={(e) => text(e.target.value)} />;
  } else if (kind === "choice" || kind === "bool") {
    const options = kind === "bool" ? ["true", "false"] : p.values!;
    control = (
      <div className="pk-options" role="radiogroup" aria-label={p.name}>
        {options.map((v) => (
          <button key={v} type="button" role="radio" aria-checked={value.text === v} className={value.text === v ? "on" : ""} onClick={() => text(value.text === v ? "" : v)}>
            {v}
          </button>
        ))}
      </div>
    );
  } else if (kind === "list" || kind === "map") {
    control = <textarea id={id} autoFocus className="mono" rows={3} spellCheck={false} value={value.text} placeholder={PLACEHOLDER[kind]} onChange={(e) => text(e.target.value)} />;
  } else {
    control = <input id={id} autoFocus spellCheck={false} value={value.text} placeholder={PLACEHOLDER[kind] ?? ""} onChange={(e) => text(e.target.value)} />;
  }
  return (
    <div className={`pk-prop open ${error ? "bad" : ""}`}>
      <button type="button" className="pk-prop-close" onClick={onToggle} aria-expanded>
        {head}
      </button>
      {doc && <p className="pk-prop-doc">{doc}</p>}
      {control}
      {error && error !== "required" && <span className="pk-error">{error}</span>}
      <div className="pk-prop-foot">
        {modes.length > 1 && (
          <div className="pk-seg" role="radiogroup" aria-label={`How ${p.name} is given`}>
            {modes.map((m) => (
              <button key={m} type="button" role="radio" aria-checked={value.mode === m} className={value.mode === m ? "on" : ""} onClick={() => value.mode !== m && onChange({ mode: m, text: "" })}>
                {MODE_LABEL[m]}
              </button>
            ))}
          </div>
        )}
        <span className="spacer" />
        {summary && (
          <button type="button" className="pk-link" onClick={() => text("")}>
            Clear
          </button>
        )}
        <button type="button" className="pk-link" onClick={onToggle}>
          Done
        </button>
      </div>
    </div>
  );
}

/** Fill in a kind's properties, beside the declaration they make. */
function DeclareForm({ row, spec, onBack, onDone }: { row: PackageRow; spec: DeclarationSpec; onBack: () => void; onDone: () => void }) {
  const library = useStore((s) => s.library);
  const files = useStore((s) => s.files);
  const activePath = useStore((s) => s.activePath);
  const mhFiles = useMemo(() => files.filter(ownFile), [files]);
  const activeRel = useMemo(() => library.find((l) => l.path === activePath)?.rel, [activePath, library]);
  const canCreate = !mhFiles.includes(NEW_FILE);
  const [target, setTarget] = useState(() => (mhFiles.includes(NEW_FILE) ? NEW_FILE : canCreate ? `+${NEW_FILE}` : activeRel && mhFiles.includes(activeRel) ? activeRel : (mhFiles[0] ?? `+${NEW_FILE}`)));
  const create = target.startsWith("+");
  const rel = create ? target.slice(1) : target;
  const taken = useMemo(() => (create ? [] : (library.find((l) => l.rel === rel)?.declarations.map((d) => d.name) ?? [])), [create, rel, library]);
  const props = useMemo(() => spec.properties ?? [], [spec]);
  const groups = useMemo(() => propertyGroups(props), [props]);
  const [group, setGroup] = useState<string | null>(groups?.[0] ?? null);
  const [name, setName] = useState(() => suggestName(spec.kind, taken));
  const [exported, setExported] = useState(true);
  const [values, setValues] = useState<Record<string, FieldValue>>(() => Object.fromEntries(props.map((p) => [p.name, initialField(p)])));
  const [open, setOpen] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [touched, setTouched] = useState(false);

  // A setting's own properties, and the ones every setting shares. A value given under another setting is not written.
  const shown = props.filter((p) => !groups || !groupOf(p) || groupOf(p) === group);
  const written = useMemo(() => Object.fromEntries(shown.map((p) => [p.name, values[p.name] ?? initialField(p)])), [shown, values]);
  const rendered = renderDeclaration({ ...spec, properties: shown }, { id: row.id, kind: spec.kind, name, exported, values: written });
  const nameError = nameProblem(name, taken);
  const blocked = !!nameError || Object.keys(rendered.errors).length > 0;
  const setCount = shown.filter((p) => valueSummary(p, written[p.name])).length;
  const submit = async () => {
    setTouched(true);
    if (blocked) return;
    setBusy(true);
    try {
      if (await declareExtension(rel, create, rendered.text)) onDone();
    } finally {
      setBusy(false);
    }
  };
  return (
    <div className="pk-setup">
      <div className="pk-setup-form">
        <button type="button" className="pk-back" onClick={onBack}>
          <ArrowLeft {...ICON} size={13} /> <span className="mono">{row.id}</span>
        </button>
        <div className="pk-head">
          <KindIcon kinds={[spec.kind]} large size={18} />
          <div className="pk-id">
            <div className="pk-name">
              New <span className="mono">{spec.kind}</span> declaration
            </div>
            <div className="pk-meta">Give it a name, then set what it needs. Whatever you leave unset keeps the package's default.</div>
          </div>
        </div>

        <div className="pk-two">
          <label className={`pk-field ${touched && nameError ? "bad" : ""}`}>
            <span>Name</span>
            <input id="pkg-name" className="mono" spellCheck={false} value={name} onChange={(e) => setName(e.target.value)} />
            {touched && nameError ? <span className="pk-error">{nameError}</span> : <span className="pk-hint">How your steps call it: {name || "Name"}.method(…)</span>}
          </label>
          <label className="pk-field">
            <span>File</span>
            <select id="pkg-file" value={target} onChange={(e) => setTarget(e.target.value)}>
              {canCreate && <option value={`+${NEW_FILE}`}>New file: {NEW_FILE}</option>}
              {mhFiles.map((f) => (
                <option key={f} value={f}>
                  {f}
                </option>
              ))}
            </select>
            <span className="pk-hint">{create ? "A file for the project's packages" : "Added beside its other declarations"}</span>
          </label>
        </div>

        <div className="pk-section-head">
          <span className="pk-section-title">
            Properties <span className="pk-count">{setCount ? `${setCount} set` : shown.length}</span>
          </span>
          {groups && (
            <div className="pk-seg" role="radiogroup" aria-label="Setting">
              {groups.map((g) => (
                <button key={g} type="button" role="radio" aria-checked={group === g} className={group === g ? "on" : ""} onClick={() => setGroup(g)}>
                  {g}
                </button>
              ))}
            </div>
          )}
        </div>
        <div className="pk-props">
          {shown.map((p) => (
            <PropertyCard
              key={p.name}
              p={p}
              value={written[p.name]}
              error={touched || rendered.errors[p.name] !== "required" ? rendered.errors[p.name] : undefined}
              open={open === p.name}
              onToggle={() => setOpen(open === p.name ? null : p.name)}
              onChange={(v) => setValues((all) => ({ ...all, [p.name]: v }))}
            />
          ))}
          {shown.length === 0 && <p className="pk-note">This kind has no property to set.</p>}
        </div>
      </div>

      <aside className="pk-setup-side">
        <div className="pk-section-title">What is written</div>
        <pre className="pk-code mono">{rendered.text}</pre>
        <label className="pk-check">
          <input type="checkbox" checked={exported} onChange={(e) => setExported(e.target.checked)} />
          <span>
            <span className="mono">export</span> it, so other files can import it
          </span>
        </label>
        <span className="spacer" />
        {touched && blocked && (
          <span className="pk-error">
            <CircleAlert {...ICON} size={13} /> Fix the marked fields first.
          </span>
        )}
        <button className="pk-btn primary wide" disabled={busy} onClick={() => void submit()}>
          {busy ? <LoaderCircle {...ICON} size={14} className="spin" /> : <Plus {...ICON} size={14} />} {create ? `Create ${rel}` : `Add to ${rel}`}
        </button>
      </aside>
    </div>
  );
}

/** Where the project's files already declare an extension of `kind`. */
function declaredIn(library: LibraryFile[], kind: string): { name: string; rel: string; path: string }[] {
  return library.filter((l) => ownFile(l.rel)).flatMap((l) => l.declarations.filter((d) => d.kind === "extension" && d.detail === kind).map((d) => ({ name: d.name, rel: l.rel, path: l.path })));
}

function KindSections({ row, spec, onSetup, onClose }: { row: PackageRow; spec: DeclarationSpec; onSetup: () => void; onClose: () => void }) {
  const library = useStore((s) => s.library);
  const used = useMemo(() => declaredIn(library, spec.kind), [library, spec.kind]);
  const undeclared = UNDECLARED[spec.kind];
  const example = used[0]?.name ?? suggestName(spec.kind, []);
  return (
    <>
      <section className="pk-section">
        <div className="pk-section-head">
          <span className="pk-section-title">
            In your files {!undeclared && <span className="pk-count">{used.length}</span>}
          </span>
          {!undeclared && (
            <button className="pk-btn ghost" onClick={onSetup}>
              <Plus {...ICON} size={13} /> New declaration
            </button>
          )}
        </div>
        {undeclared ? (
          <p className="pk-note">{undeclared}</p>
        ) : used.length ? (
          <div className="pk-props">
            {used.map((u) => (
              <button
                key={`${u.path}:${u.name}`}
                className="pk-prop"
                onClick={() => {
                  onClose();
                  void openFile(u.path);
                }}
                title={`Open ${u.rel}`}
              >
                <span className="pk-prop-top">
                  <FileCode2 {...ICON} size={14} />
                  <b className="mono">{u.name}</b>
                  <span className="pk-type mono">extension {spec.kind}</span>
                  <span className="spacer" />
                  <span className="pk-unset">{u.rel}</span>
                  <ChevronRight {...ICON} size={14} />
                </span>
              </button>
            ))}
            {row.kinds.length > 0 && <p className="pk-note small">Every `extension {spec.kind}` of your files is listed: a file does not say here which package serves it.</p>}
          </div>
        ) : (
          <div className="pk-callout">
            <div>
              <b>Not used yet.</b> Declare it once and your steps can call it by name.
            </div>
            <button className="pk-btn primary" onClick={onSetup}>
              <Plus {...ICON} size={14} /> Set it up
            </button>
          </div>
        )}
      </section>
      {!!spec.methods?.length && (
        <section className="pk-section">
          <div className="pk-section-head">
            <span className="pk-section-title">
              What it can do <span className="pk-count">{spec.methods.length}</span>
            </span>
          </div>
          <div className="pk-props">
            {spec.methods.map((m) => (
              <div key={m.name} className="pk-method">
                <code className="mono">
                  <span className="pk-recv">{example}.</span>
                  <b>{m.name}</b>
                  {(m.signature ?? `${m.name}()`).slice(m.name.length)}
                </code>
                {m.documentation && <span className="pk-prop-doc">{firstSentence(m.documentation)}</span>}
              </div>
            ))}
          </div>
        </section>
      )}
    </>
  );
}

function Detail({ row, busy, onInstall, onClose }: { row: PackageRow; busy: boolean; onInstall: () => void; onClose: () => void }) {
  const [setup, setSetup] = useState<string | null>(null);
  const pkg = row.installed;
  useEffect(() => setSetup(null), [row.id]);
  const spec = pkg?.declarations.find((d) => d.kind === setup);
  if (pkg?.ok && spec) return <DeclareForm row={row} spec={spec} onBack={() => setSetup(null)} onDone={onClose} />;
  return (
    <div className="pk-detail">
      <div className="pk-head">
        <KindIcon kinds={row.kinds} large size={18} />
        <div className="pk-id">
          <div className="pk-name mono">{row.id}</div>
          <div className="pk-meta">
            {row.kinds.map((k) => KIND_LABEL[k] ?? k).join(", ")}
            {pkg ? ` · version ${pkg.version}` : ""}
            {row.official ? " · official package" : ""}
            {pkg?.origin === "bundled" ? " · bundled with mhl" : ""}
          </div>
        </div>
        {pkg ? (
          <span className={`pk-status ${pkg.ok ? "ok" : "bad"}`}>
            {pkg.ok ? <Check {...ICON} size={13} /> : <CircleAlert {...ICON} size={13} />} {pkg.ok ? "Installed" : "Broken"}
          </span>
        ) : (
          <button className="pk-btn primary" disabled={busy} onClick={onInstall}>
            {busy ? <LoaderCircle {...ICON} size={14} className="spin" /> : <Download {...ICON} size={14} />} {busy ? "Installing…" : "Install"}
          </button>
        )}
      </div>
      {row.summary && <p className="pk-desc">{row.summary}</p>}
      {!pkg && (
        <section className="pk-section">
          <div className="pk-section-head">
            <span className="pk-section-title">What installing does</span>
          </div>
          <ol className="pk-steps">
            <li>
              Downloads the archive this runtime's official list pins for <span className="mono">{row.id}</span>, and checks it against its hash.
            </li>
            <li>
              Unpacks it under <span className="mono">.mhl/extensions</span> and records it in <span className="mono">.mhl/extensions.lock</span>. Commit both.
            </li>
            <li>Then you set it up here: a form of its properties writes the declaration into one of your files.</li>
          </ol>
        </section>
      )}
      {pkg && !pkg.ok && (
        <div className="pk-callout warn">
          <div>
            <b>This copy cannot be used.</b> {pkg.problem || "Its files do not match the lock."}
          </div>
          {row.official && (
            <button className="pk-btn" disabled={busy} onClick={onInstall}>
              {busy ? <LoaderCircle {...ICON} size={14} className="spin" /> : <Download {...ICON} size={14} />} Install again
            </button>
          )}
        </div>
      )}
      {pkg?.ok && pkg.declarations.map((d) => <KindSections key={d.kind} row={row} spec={d} onSetup={() => setSetup(d.kind)} onClose={onClose} />)}
    </div>
  );
}

function Row({ r, active, busy, onPick, onInstall }: { r: PackageRow; active: boolean; busy: boolean; onPick: () => void; onInstall: () => void }) {
  return (
    <div className={`pk-row ${active ? "active" : ""}`}>
      <button className="pk-row-main" onClick={onPick} aria-current={active}>
        <KindIcon kinds={r.kinds} />
        <span className="pk-row-text">
          <span className="pk-row-id mono">{r.id}</span>
          <span className="pk-row-sum">{r.summary || r.kinds.join(", ")}</span>
        </span>
      </button>
      {r.installed ? (
        <span className={`pk-row-state ${r.installed.ok ? "ok" : "bad"}`} title={r.installed.ok ? `Installed, version ${r.installed.version}` : "Broken"}>
          {r.installed.ok ? <Check {...ICON} size={14} /> : <CircleAlert {...ICON} size={14} />}
        </span>
      ) : (
        <button className="pk-row-install" disabled={busy} onClick={onInstall} title={`Install ${r.id}`} aria-label={`Install ${r.id}`}>
          <Download {...ICON} size={14} />
        </button>
      )}
    </div>
  );
}

export function PackagesDialog() {
  const root = useStore((s) => s.root);
  const [catalog, setCatalog] = useState<Catalog | null>(null);
  const [error, setError] = useState("");
  const [selected, setSelected] = useState<string | null>(null);
  const [busy, setBusy] = useState<string | null>(null);
  const [query, setQuery] = useState("");
  const close = useCallback(() => set({ packagesOpen: false }), []);

  const load = useCallback(async () => {
    if (!root) return;
    try {
      setCatalog(await api.extensionCatalog(root));
      setError("");
    } catch (e) {
      setError(errorText(e));
    }
  }, [root]);
  useEffect(() => void load(), [load]);
  useEffect(() => {
    const key = (e: KeyboardEvent) => e.key === "Escape" && close();
    window.addEventListener("keydown", key);
    return () => window.removeEventListener("keydown", key);
  }, [close]);

  const rows = useMemo(() => (catalog ? packageRows(catalog) : []), [catalog]);
  const matching = useMemo(() => rows.filter((r) => matchesQuery(r, query)), [rows, query]);
  // The one picked stays shown while the search narrows the list: a form being filled in is not thrown away.
  const row = rows.find((r) => r.id === selected) ?? matching[0] ?? rows[0];
  const install = async (id: string) => {
    setBusy(id);
    setSelected(id);
    try {
      if (await installPackage(id)) await load();
    } finally {
      setBusy(null);
    }
  };
  const group = (title: string, list: PackageRow[]) =>
    list.length > 0 && (
      <>
        <div className="pk-group">
          {title} <span className="pk-count">{list.length}</span>
        </div>
        {list.map((r) => (
          <Row key={r.id} r={r} active={r.id === row?.id} busy={busy !== null} onPick={() => setSelected(r.id)} onInstall={() => void install(r.id)} />
        ))}
      </>
    );
  return (
    <div className="pkg-overlay" onMouseDown={(e) => e.target === e.currentTarget && close()}>
      <div className="pkg-dialog pk-dialog" role="dialog" aria-modal="true" aria-label="Packages">
        <header className="pkg-head">
          <Package {...ICON} size={16} />
          <h2>Packages</h2>
          <span className="muted small">Capabilities your workflows declare with `extension`: MCP servers, models, data, state</span>
          <span className="spacer" />
          <button className="tb-btn" onClick={close} aria-label="Close" title="Close (Esc)">
            <X {...ICON} />
          </button>
        </header>
        {error ? (
          <div className="pkg-empty">
            <CircleAlert {...ICON} size={18} /> {error}
          </div>
        ) : !catalog ? (
          <div className="pkg-empty">
            <LoaderCircle {...ICON} size={18} className="spin" /> Asking the runtime…
          </div>
        ) : (
          <div className="pk-body">
            <nav className="pk-list" aria-label="Packages">
              <label className="pk-search">
                <Search {...ICON} size={14} />
                <input autoFocus type="search" spellCheck={false} placeholder="Search packages" aria-label="Search packages" value={query} onChange={(e) => setQuery(e.target.value)} />
              </label>
              <div className="pk-list-scroll">
                {group(
                  "In this project",
                  matching.filter((r) => r.installed),
                )}
                {group(
                  "Available",
                  matching.filter((r) => !r.installed),
                )}
                {matching.length === 0 && <p className="pk-note pad">No package matches “{query}”.</p>}
              </div>
            </nav>
            {row ? <Detail key={row.id} row={row} busy={busy === row.id} onInstall={() => void install(row.id)} onClose={close} /> : <div className="pkg-empty">Nothing to show.</div>}
          </div>
        )}
      </div>
    </div>
  );
}
