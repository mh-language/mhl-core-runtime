package lsp

import "strings"

// This file is the LSP's hand-maintained catalogue of every built-in
// callable's signature — the data behind a completion item's `detail`/
// `documentation` and the whole `textDocument/signatureHelp` response.
//
// There is no single source these are generated from: they mirror, by hand,
//   - native ops   -> internal/engine/interpreter/tool.go   (nativeOpCall)
//   - collection   -> internal/engine/interpreter/eval.go   (callValueMethod)
//   - memory       -> internal/engine/interpreter/memory_ops.go
//   - agent.run    -> internal/engine/interpreter/agent.go
//   - globals      -> internal/engine/interpreter/eval.go   (log/fail/env)
//   - assertions   -> internal/engine/interpreter/test.go   (runAssertion)
// and the same surface documented in docs/site/stdlib.html. signatures_test.go
// fails if the method *sets* here drift from the LSP's own symbol tables
// (nativeSymbols, stringMethods, ...), which in turn mirror the interpreter.
//
// The `extension` declarations (`extension <kind> <Name>`)
// are the exception: their signatures come from the registered adapters'
// MethodSpec metadata via extensions.go, not from a hand copy here.

// sig is one callable's human-facing signature. Label is the full
// "name(params) -> ret" line shown in the UI; Params is the ordered
// parameter list, used by signature help to point at the active argument;
// Doc is a one-line Markdown explanation. ParamDocs optionally maps a
// parameter name (one of Params) to its own focused explanation — shown
// specifically for whichever argument the cursor is on right now
// (signaturehelp.go), rather than making the reader find it inside Doc's
// one paragraph for the whole call. Left nil (the default for every entry
// that hasn't been given one yet) when Doc alone is enough — a call with
// few, self-explanatory parameters doesn't need it; one with many
// same-shaped optional parameters (http.*'s dozen) benefits from it most.
type sig struct {
	Label     string
	Params    []string
	Doc       string
	ParamDocs map[string]string
}

// htmlElementParamDocs is the per-parameter documentation shared by
// html.get_element/get_elements (and, for "node", get_element_by_id) — the
// `class`-vs-everything-else matching rule that get_element's own Doc
// otherwise buries in the middle of one paragraph about the whole call.
var htmlElementParamDocs = map[string]string{
	"node": "Subtree to search — node itself is included in the match, not just its descendants.",
	"tag":  "Lower-cased tag name to require, e.g. `\"div\"`. Omitted: any tag matches.",
	"attrs": "`{string: string}` attribute filter — every entry must match. `class` matches by space-separated " +
		"token (present among the node's own class tokens, in any order, alongside others); every other " +
		"attribute matches by exact value.",
}

// --- native operations, keyed "namespace.method" -------------------------

var nativeSigs = map[string]sig{
	"cmd.exec": {
		Label:  "cmd.exec(command: string | string[], timeout?: duration, encoding?: string, cwd?: string, on_timeout?: string, env?: object, env_remove?: string[], env_clear?: bool, sandbox?: object) -> {stdout: string, stderr: string, exit_code: number}",
		Params: []string{"command", "timeout", "encoding", "cwd", "on_timeout", "env", "env_remove", "env_clear", "sandbox"},
		Doc:    "Runs a subprocess. A non-zero `exit_code` is returned, not raised. Prefer the argv-array form. `timeout` is a duration literal, a duration string (`\"30s\"`, e.g. from `env(...)`) or a number of seconds; any other value raises. `encoding` (e.g. `\"ibm850\"`, `\"windows-1252\"`) decodes `stdout`/`stderr` to UTF-8. `cwd` is the directory the command starts in, as `cd cwd && command` (a relative command path such as `./gradlew` resolves there; a relative `cwd` against mhl's working directory); a missing or non-directory `cwd` raises before anything runs. `on_timeout` is `\"error\"` (default: outliving `timeout` raises) or `\"result\"`: the killed command returns `{stdout, stderr, exit_code: -1, timed_out: true}` (output up to the kill) and any other result carries `timed_out: false`. `env` (an object of strings to set), `env_remove` (names to drop) and `env_clear` (`true` = start empty; Windows adds SYSTEMROOT) shape the child's environment, applied clear → remove → set; without them it inherits mhl's, `--env-file` included. `sandbox: {image, network?, read_only?, credentials?}` runs the command in a fresh container (Docker or Podman) with `cwd` mounted at `/work`: no network unless `network: true`, only what `env` sets, removed afterwards; `credentials: [\"~/.codex\"]` mounts paths under your home read-write under the container's HOME; no container runtime raises before anything runs.",
	},
	"cmd.exec_all": {
		Label:  "cmd.exec_all(commands: (string | string[])[], timeout?: duration, encoding?: string, cwd?: string, on_timeout?: string, env?: object, env_remove?: string[], env_clear?: bool, sandbox?: object) -> {stdout, stderr, exit_code}[]",
		Params: []string{"commands", "timeout", "encoding", "cwd", "on_timeout", "env", "env_remove", "env_clear", "sandbox"},
		Doc:    "Runs each command concurrently; results come back in input order. `timeout` applies per command and takes the same values as in `cmd.exec`; `encoding` decodes every `stdout`/`stderr` to UTF-8; `cwd`, `env`, `env_remove`, `env_clear` and `sandbox` (as in `cmd.exec`) apply to every command, each in its own container. A command that outlives `timeout` raises for the whole batch unless `on_timeout: \"result\"`, which makes it that command's result (`timed_out: true`, `exit_code: -1`) and keeps the others.",
	},
	"git.diff": {
		Label:  "git.diff(target?: string, dir?: string) -> string",
		Params: []string{"target", "dir"},
		Doc:    "`git [-C dir] diff [target]`. Plain text; a non-zero exit raises.",
	},
	"git.add": {
		Label:  "git.add(paths: string[], dir?: string) -> {stdout, stderr, exit_code}",
		Params: []string{"paths", "dir"},
		Doc:    "`git [-C dir] add -A -- <paths>`. At least one path is required.",
	},
	"git.commit": {
		Label:  "git.commit(message: string, paths?: string[], dir?: string) -> {stdout, stderr, exit_code}",
		Params: []string{"message", "paths", "dir"},
		Doc:    "`git [-C dir] commit -m message [-- paths]`. Message must be non-empty; it is passed as one argument, never shell-quoted.",
	},
	"git.status": {
		Label:  "git.status(paths?: string[], dir?: string) -> {stdout, stderr, exit_code}",
		Params: []string{"paths", "dir"},
		Doc:    "`git [-C dir] status --short`. A non-zero exit (e.g. `dir` is not a repo) is a value to inspect, not a raise.",
	},
	"git.rev_parse": {
		Label:  "git.rev_parse(ref: string, dir?: string) -> string",
		Params: []string{"ref", "dir"},
		Doc:    "`git [-C dir] rev-parse --short <ref>`, trimmed. A bad ref raises.",
	},
	"git.log": {
		Label:  "git.log(n: number, dir?: string) -> string",
		Params: []string{"n", "dir"},
		Doc:    "`git [-C dir] log -n <n> --oneline`. `n` must be positive.",
	},
	"fs.read":      {Label: "fs.read(path: string, encoding?: string) -> string", Params: []string{"path", "encoding"}, Doc: "Full file contents. Raises if unreadable. `encoding` (`\"utf-8\"`, `\"windows-1252\"`, `\"latin1\"`, `\"utf-16\"`, `\"utf-16le\"`, `\"auto\"`, any WHATWG/IANA name) decodes the bytes to UTF-8; omitted passes them through unchanged."},
	"fs.exists":    {Label: "fs.exists(path: string) -> bool", Params: []string{"path"}, Doc: "A stat error other than \"not found\" raises."},
	"fs.write":     {Label: "fs.write(path: string, content: string, encoding?: string) -> bool", Params: []string{"path", "content", "encoding"}, Doc: "Truncates and writes, creating parent directories. Returns `true`. `encoding` transcodes from UTF-8 (`\"utf-8-bom\"`/`\"utf-16\"` write a BOM); an unrepresentable character raises."},
	"fs.append":    {Label: "fs.append(path: string, content: string, encoding?: string) -> bool", Params: []string{"path", "content", "encoding"}, Doc: "Appends, creating parent directories. Returns `true`. `encoding` as in `fs.write`; a BOM is written only into a new or empty file."},
	"fs.delete":    {Label: "fs.delete(path: string) -> bool", Params: []string{"path"}, Doc: "Removes a file or empty directory. Raises if it can't."},
	"fs.join":      {Label: "fs.join(...segments: string) -> string", Params: []string{"segments"}, Doc: "OS-appropriate path join of one or more segments."},
	"fs.list":      {Label: "fs.list(dir: string) -> string[]", Params: []string{"dir"}, Doc: "Deprecated: `dir.list` under a second name — write `dir.list(path)`."},
	"dir.list":     {Label: "dir.list(path: string) -> string[]", Params: []string{"path"}, Doc: "Immediate entries in the directory, sorted by name."},
	"dir.create":   {Label: "dir.create(path: string) -> bool", Params: []string{"path"}, Doc: "Creates the directory and missing parents. Succeeds if it already exists."},
	"dir.exists":   {Label: "dir.exists(path: string) -> bool", Params: []string{"path"}, Doc: "True only when the path exists and is a directory."},
	"dir.clear":    {Label: "dir.clear(path: string) -> bool", Params: []string{"path"}, Doc: "Leaves `path` as an existing, empty directory: creates it when absent, removes everything inside it (any depth) when present, keeps the directory itself. Refuses an empty path, a filesystem root, the working directory or an ancestor of it, and a symbolic link."},
	"dir.delete":   {Label: "dir.delete(path: string) -> bool", Params: []string{"path"}, Doc: "Removes an empty directory. Raises for files, missing paths, or non-empty directories."},
	"http.get":     httpSig("get"),
	"http.post":    httpSig("post"),
	"http.put":     httpSig("put"),
	"http.patch":   httpSig("patch"),
	"http.delete":  httpSig("delete"),
	"http.head":    httpSig("head"),
	"http.options": httpSig("options"),
	"http.download": {
		Label: "http.download(url: string, path: string, headers?, query?, timeout?: duration, " +
			"raise_for_status?: bool, auth?, tls?, proxy?: string) -> {status: number, path: string, bytes: number, ok: bool, headers: {string: string}}",
		Params: []string{"url", "path", "headers", "query", "timeout", "raise_for_status", "auth", "tls", "proxy"},
		Doc: "Streams a GET response straight to `path` — atomic write, parent directories created — instead of returning the body. " +
			"On a non-2xx response no file is written and `ok` is false (unless `raise_for_status` is set). Shares the http option surface.",
		ParamDocs: withParamDoc(httpParamDocs, "path",
			"Destination file path for the downloaded content. Parent directories are created; the write is atomic (nothing partial is left on failure). No file is written for a non-2xx response unless `raise_for_status` is set."),
	},
	"json.parse":       {Label: "json.parse(text: string) -> any", Params: []string{"text"}, Doc: "Parses a JSON document. Invalid JSON raises."},
	"json.parse_lines": {Label: "json.parse_lines(text: string) -> any[]", Params: []string{"text"}, Doc: "Parses JSON-lines (one value per line)."},
	"json.stringify":   {Label: "json.stringify(value: any) -> string", Params: []string{"value"}, Doc: "Serializes to JSON; object keys are emitted in sorted order."},
	"log.info":         {Label: "log.info(...values: any) -> null", Params: []string{"values"}, Doc: "Writes `[INFO] ` + the space-joined values."},
	"log.warn":         {Label: "log.warn(...values: any) -> null", Params: []string{"values"}, Doc: "Writes `[WARN] ` + the space-joined values."},
	"log.error":        {Label: "log.error(...values: any) -> null", Params: []string{"values"}, Doc: "Writes `[ERROR] ` + the space-joined values. Does not raise or change the exit code."},
	"time.now":         {Label: "time.now() -> datetime", Params: nil, Doc: "Current instant as a `datetime`: an RFC3339 UTC string."},
	"time.parse":       {Label: "time.parse(text: string, layout?: string, zone?: string) -> datetime", Params: []string{"text", "layout", "zone"}, Doc: "Normalizes `text` to a `datetime` (RFC3339 UTC). With no `layout`, `text` is RFC3339 or a `date` (`2026-01-31`), read as that day's midnight: in UTC, or in `zone:` when given. `layout` is a Go reference layout or friendly tokens (`dd/MM/yyyy`). With `zone:` (an IANA name such as `\"America/Sao_Paulo\"`), a text without an offset is read as that zone's wall clock. Unparseable input or an unknown zone raises."},
	"time.format":      {Label: "time.format(value: datetime, layout?: string, zone?: string) -> string", Params: []string{"value", "layout", "zone"}, Doc: "Formats a `datetime` (an RFC3339 string) with `layout`; `\"yyyy-MM-dd\"` gives its `date`. A `date` is accepted as that day's midnight UTC. With `zone:` (an IANA name such as `\"America/Sao_Paulo\"`), renders that zone's wall clock, daylight saving included; with no layout, RFC3339 with the zone's offset. An unknown zone raises."},
	"time.add":         {Label: "time.add(value: datetime, duration: duration) -> datetime", Params: []string{"value", "duration"}, Doc: "Returns `value + duration` as a `datetime` (RFC3339 UTC). A `date` is accepted as that day's midnight UTC. `duration` is a duration literal (`7d`), a duration string (`\"7d\"`) or a number of seconds (negative subtracts)."},
	"time.diff":        {Label: "time.diff(a: datetime, b: datetime) -> number", Params: []string{"a", "b"}, Doc: "Seconds in `a - b` (negative when `a` is earlier). A `date` is accepted as that day's midnight UTC."},
	"time.compare":     {Label: "time.compare(a: datetime, b: datetime) -> number", Params: []string{"a", "b"}, Doc: "`-1` if `a < b`, `0` if equal, `1` if `a > b`. A `date` is accepted as that day's midnight UTC."},
	"time.sleep":       {Label: "time.sleep(duration: duration) -> null", Params: []string{"duration"}, Doc: "Blocks for `duration` (e.g. `500ms`, `2s`, or a duration string / number of seconds). Cancellation-aware: a run-level cancel or the step's `timeout` firing interrupts it and fails the step. A non-positive value is a no-op."},
	"uuid.v4":          {Label: "uuid.v4() -> string", Params: nil, Doc: "Random (version 4) UUID as a canonical 36-char lowercase string. Raises on entropy failure."},
	"uuid.v7":          {Label: "uuid.v7() -> string", Params: nil, Doc: "Time-ordered (version 7) UUID as a canonical 36-char lowercase string: 48-bit ms timestamp + random. Sorts in creation order. Raises on entropy failure."},
	"uuid.is_valid":    {Label: "uuid.is_valid(value: any, version?: number) -> bool", Params: []string{"value", "version"}, Doc: "`true` when `value` is a string in the canonical 36-char 8-4-4-4-12 hex form (either case; no braces, `urn:uuid:` or unhyphenated form). With `version:` (1..8), also requires that version and the RFC 9562 variant. A non-string `value` (`null` included) is `false`; a `version` outside 1..8 raises."},
	"os.user":          {Label: "os.user() -> string", Params: nil, Doc: "OS account name running the mhl process. Raises if the account can't be looked up (e.g. no matching /etc/passwd entry)."},
	"os.home_dir":      {Label: "os.home_dir() -> string", Params: nil, Doc: "Current user's home directory. Raises if it can't be determined."},
	"os.hostname":      {Label: "os.hostname() -> string", Params: nil, Doc: "The host's name as reported by the kernel. Raises if it can't be read."},
	"os.platform":      {Label: "os.platform() -> string", Params: nil, Doc: "Target OS the running binary was built for: \"darwin\", \"linux\", or \"windows\"."},
	"os.arch":          {Label: "os.arch() -> string", Params: nil, Doc: "Target architecture the running binary was built for, e.g. \"amd64\" or \"arm64\"."},
	"os.cwd":           {Label: "os.cwd() -> string", Params: nil, Doc: "The interpreter process's current working directory — what relative fs.*/dir.* paths resolve against. Raises if it can't be read."},
	"os.pid":           {Label: "os.pid() -> number", Params: nil, Doc: "The mhl process's OS process id."},
	"os.executable":    {Label: "os.executable() -> string", Params: nil, Doc: "Path of the running mhl binary itself (Go's os.Executable). Not guaranteed to be resolved through symlinks, and not guaranteed to still exist if the binary was moved or removed after the process started. Raises if it can't be determined."},
	"html.parse": {
		Label:  "html.parse(text: string) -> object",
		Params: []string{"text"},
		Doc:    "Parses text as an HTML fragment into {tag, attrs, text, children} nodes (json.parse's plain-value contract, not an opaque handle); root is always a synthetic {tag: \"#fragment\", ...}. Comments and whitespace-only text nodes are dropped. Never raises.",
	},
	"html.get_element": {
		Label:     "html.get_element(node: object, tag?: string, attrs?: {string: string}) -> object | null",
		Params:    []string{"node", "tag", "attrs"},
		Doc:       "First node in node's subtree (node itself included) matching tag/attrs, depth-first; null if none does. `class` in attrs matches by space-separated token, every other attribute by exact value.",
		ParamDocs: htmlElementParamDocs,
	},
	"html.get_elements": {
		Label:     "html.get_elements(node: object, tag?: string, attrs?: {string: string}) -> object[]",
		Params:    []string{"node", "tag", "attrs"},
		Doc:       "Every node in node's subtree (node itself included) matching tag/attrs, depth-first — the same matching rules as get_element().",
		ParamDocs: htmlElementParamDocs,
	},
	"html.get_element_by_id": {
		Label:  "html.get_element_by_id(node: object, id: string) -> object | null",
		Params: []string{"node", "id"},
		Doc:    "Shorthand for get_element(node, attrs: {id: id}).",
		ParamDocs: map[string]string{
			"node": htmlElementParamDocs["node"],
			"id":   "Value to match against the node's `id` attribute (exact value, no token splitting — `id` isn't `class`).",
		},
	},
	"html.get_attribute": {
		Label:  "html.get_attribute(element: object, name: string, default?: any) -> any",
		Params: []string{"element", "name", "default"},
		Doc:    "The value of element's attrs[name], or default (null when omitted) if absent — never raises, even when element isn't an element node.",
		ParamDocs: map[string]string{
			"element": "The node to read from. Never raises, even when this isn't an element node — e.g. a get_element() miss (`null`) passed straight through.",
			"name":    "Attribute name to read, e.g. `\"href\"`.",
			"default": "Value returned when `name` is absent on `element`. Defaults to `null` when omitted.",
		},
	},
	"html.get_text": {
		Label:  "html.get_text(node: object) -> string",
		Params: []string{"node"},
		Doc:    "Concatenates every #text descendant of node (node itself included), in document order — the textContent equivalent. No separator is inserted between sibling text runs.",
	},
	"html.to_html": {
		Label:  "html.to_html(node: object) -> string",
		Params: []string{"node"},
		Doc:    "Serializes node back to an HTML string — the inverse of html.parse(). A \"#fragment\" node serializes each of its children in turn. Attributes are written in name order (the source's order is not kept).",
	},
	"html.escape": {
		Label:  "html.escape(text: string) -> string",
		Params: []string{"text"},
		Doc:    "Escapes <, >, &, ' and \" so text is safe to splice into HTML content. Same escaping as html.attr_escape — safe for a quoted attribute value too.",
	},
	"html.attr_escape": {
		Label:  "html.attr_escape(text: string) -> string",
		Params: []string{"text"},
		Doc:    "Escapes <, >, &, ' and \" so text is safe inside a single- or double-quoted HTML attribute value. Same escaping as html.escape.",
	},
}

// httpSig builds the signature entry for one http.<verb> native op — they
// all share the same parameter surface (internal/engine/interpreter/tool.go
// httpOptions), so only the verb in the label differs.
// httpParamDocs is the per-parameter documentation shared by every http.<verb>
// call (they all take the same option surface) — surfaced by signature help
// for whichever one argument the cursor is currently on
// (signaturehelp.go), since the one-paragraph sig.Doc for the whole call
// has nowhere near enough room to spell out what each of the dozen options
// actually does or which ones are mutually exclusive.
var httpParamDocs = map[string]string{
	"url":              "Request URL. May be given positionally (the first argument) or as the named `url:` argument — both forms are equivalent.",
	"headers":          "`{string: string}` extra request headers. An explicit `Authorization` here wins over `auth:`; sensitive header/cookie values are redacted from logs.",
	"query":            "`{string: string}` query parameters — URL-encoded and merged into `url`'s existing query string, so `url` may already carry some.",
	"body":             "Any JSON-encodable value (object, array, string, number, bool). Serialized as the request body and sets `Content-Type: application/json`. Mutually exclusive with `text`/`form` — use at most one.",
	"text":             "Raw string request body, sent exactly as written with no encoding and no automatic `Content-Type`. Mutually exclusive with `body`/`form`.",
	"form":             "`{string: string}` sent as an `application/x-www-form-urlencoded` body. Mutually exclusive with `body`/`text`.",
	"timeout":          "Request timeout: a duration literal (`10s`, `2m`), a duration string (`\"10s\"`, e.g. from `env(...)`) or a number of seconds. Defaults to 30s if omitted; any other value raises.",
	"follow_redirects": "`bool`, defaults to `true`. Set `false` to get the 3xx redirect response itself back instead of the request transparently following it.",
	"raise_for_status": "`bool`, defaults to `false` — a non-2xx response is returned as a normal value (check `.ok`/`.status`), not raised. Set `true` to raise on any non-2xx status instead.",
	"auth":             "`{bearer: string}` or `{basic: {user: string, password: string}}`. Builds the `Authorization` header for you, unless `headers:` already set one explicitly.",
	"tls":              "`{cert?: string, key?: string, ca?: string, insecure?: bool}` — `cert`/`key` are PEM client-certificate paths (mutual TLS), `ca` adds a trusted CA bundle, `insecure: true` skips server certificate verification (development only, never for production traffic).",
	"proxy":            "Explicit `http://`/`https://`/`socks5://` proxy URL for this one call. Omit it to fall back to the standard `HTTP_PROXY`/`HTTPS_PROXY` environment variables.",
}

// withParamDoc returns a copy of base with name's doc set to doc — used to
// extend a shared ParamDocs map (httpParamDocs) for one call whose surface
// is almost, but not quite, identical (http.download's `path`), without
// mutating the map every other http.<verb> sig still points at.
func withParamDoc(base map[string]string, name, doc string) map[string]string {
	out := make(map[string]string, len(base)+1)
	for k, v := range base {
		out[k] = v
	}
	out[name] = doc
	return out
}

func httpSig(verb string) sig {
	return sig{
		Label: "http." + verb + "(url: string, headers?, query?, body?, text?, form?, timeout?: duration, " +
			"follow_redirects?: bool, raise_for_status?: bool, auth?: {bearer, basic}, tls?: {cert, key, ca, insecure}, proxy?: string) " +
			"-> {status: number, body: string, headers: {string: string}, ok: bool, json: any}",
		Params: []string{"url", "headers", "query", "body", "text", "form", "timeout", "follow_redirects", "raise_for_status", "auth", "tls", "proxy"},
		Doc: "Issues an HTTP " + strings.ToUpper(verb) + ". `body` is JSON-encoded (sets `Content-Type: application/json`); " +
			"`text`/`form` are the raw and form-encoded alternatives (pick one). `tls.cert`/`tls.key` are PEM client-certificate " +
			"paths. `proxy` overrides `HTTP(S)_PROXY` for this call. A transport failure raises; a non-2xx status is returned in " +
			"`status` unless `raise_for_status` is set.",
		ParamDocs: httpParamDocs,
	}
}

// --- collection / value methods, keyed by method name -------------------

var commonMethodSigs = map[string]sig{
	"size":       {Label: "size() -> number", Params: nil, Doc: "Element count (array), entry count (object), or byte length (string)."},
	"is_empty":   {Label: "is_empty() -> bool", Params: nil, Doc: "Equivalent to `size() == 0`."},
	"equals":     {Label: "equals(other: any) -> bool", Params: []string{"other"}, Doc: "Type-aware, order-sensitive deep comparison — the same equality `==` and `are_equal` use. Alias: `deep_equal`."},
	"deep_equal": {Label: "deep_equal(other: any) -> bool", Params: []string{"other"}, Doc: "Alias of `equals`."},
}

var numberMethodSigs = map[string]sig{
	"floor": {Label: "floor() -> int", Params: nil, Doc: "The whole number at or below this one: `2.7` → `2`, `-2.1` → `-3`."},
	"ceil":  {Label: "ceil() -> int", Params: nil, Doc: "The whole number at or above this one: `2.1` → `3`, `-2.7` → `-2`."},
	"trunc": {Label: "trunc() -> int", Params: nil, Doc: "This number with its fraction dropped, toward zero: `2.7` → `2`, `-2.7` → `-2`."},
	"round": {Label: "round(digits?: int) -> number", Params: []string{"digits"}, Doc: "The nearest whole number, a half going away from zero (`2.5` → `3`, `-2.5` → `-3`). With `digits` (0 to 15), keeps that many decimal places instead: `3.14159.round(2)` → `3.14`."},
}

var stringMethodSigs = map[string]sig{
	"split":           {Label: "split(separator: string) -> string[]", Params: []string{"separator"}, Doc: "Splits on every occurrence of `separator`."},
	"replace":         {Label: "replace(old: string, new: string) -> string", Params: []string{"old", "new"}, Doc: "Replaces all occurrences of `old`."},
	"contains":        {Label: "contains(sub: string) -> bool", Params: []string{"sub"}, Doc: "Whether the string contains `sub`."},
	"starts_with":     {Label: "starts_with(prefix: string) -> bool", Params: []string{"prefix"}, Doc: ""},
	"ends_with":       {Label: "ends_with(suffix: string) -> bool", Params: []string{"suffix"}, Doc: ""},
	"matches":         {Label: "matches(pattern: string) -> bool", Params: []string{"pattern"}, Doc: "Whole-string match against an RE2 regex (Go `regexp` syntax) — the entire string must match, not just some substring of it."},
	"trim":            {Label: "trim() -> string", Params: nil, Doc: "Strips leading and trailing whitespace."},
	"to_upper":        {Label: "to_upper() -> string", Params: nil, Doc: ""},
	"to_lower":        {Label: "to_lower() -> string", Params: nil, Doc: ""},
	"substring":       {Label: "substring(start: number, end: number) -> string", Params: []string{"start", "end"}, Doc: "Byte range `[start, end)`; both bounds must be integers within `[0, size()]`."},
	"remove":          {Label: "remove(from: number, to: number) -> string", Params: []string{"from", "to"}, Doc: "Removes the byte range `[from, to)`; both bounds must be integers within `[0, size()]`, the complement of substring()."},
	"remove_content":  {Label: "remove_content(from: string, to: string) -> string", Params: []string{"from", "to"}, Doc: "Removes the first occurrence of `from`, through the end of the first `to` found after it — both markers included. Raises if either marker isn't found."},
	"target":          {Label: "target(target: string) -> string", Params: []string{"target"}, Doc: "The prompt variant `target` selects (a `for` arm: exact pattern, then longest `prefix*`, then `default`) when the string is a rendered prompt with variants — typically `prompt.target(...)` in an agent's `stdin:`/`args`. Any other string (a literal, a transformed prompt) is returned unchanged."},
	"extract_content": {Label: "extract_content(from: string, to: string) -> string", Params: []string{"from", "to"}, Doc: "Keeps only the first occurrence of `from`, through the end of the first `to` found after it — both markers included; the complement of remove_content(). Raises if either marker isn't found."},
}

var arrayMethodSigs = map[string]sig{
	"contains":  {Label: "contains(value: any) -> bool", Params: []string{"value"}, Doc: "Deep equality against each element."},
	"get_index": {Label: "get_index(index: number) -> any", Params: []string{"index"}, Doc: "Element at `index` (0-based integer). Out of range raises."},
	"index_of":  {Label: "index_of(value: any) -> number", Params: []string{"value"}, Doc: "First deep-equal position, or `-1`."},
	"filter":    {Label: "filter(predicate: (item: any) -> bool) -> any[]", Params: []string{"predicate"}, Doc: "New array of the elements for which `predicate` is true."},
	"find":      {Label: "find(predicate: (item: any) -> bool) -> any", Params: []string{"predicate"}, Doc: "First matching element, or `null`."},
	"sort_by":   {Label: "sort_by(key: (item: any) -> any) -> any[]", Params: []string{"key"}, Doc: "New array, ascending by the key each element maps to."},
	"map":       {Label: "map(transform: (item: any) -> any) -> any[]", Params: []string{"transform"}, Doc: "New array of `transform` applied to each element."},
	"flat_map":  {Label: "flat_map(transform: (item: any) -> any[]) -> any[]", Params: []string{"transform"}, Doc: "New array concatenating the array each element's transform returns — `dirs.flat_map((d) -> [\"--add-dir\", d])`. A transform result that isn't an array is an error."},
	"reduce":    {Label: "reduce(combine: (acc: any, item: any) -> any, initial: any) -> any", Params: []string{"combine", "initial"}, Doc: "Folds the array left-to-right starting from `initial`."},
	"any":       {Label: "any(predicate: (item: any) -> bool) -> bool", Params: []string{"predicate"}, Doc: "Whether `predicate` is true for at least one element (`false` for an empty array)."},
	"all":       {Label: "all(predicate: (item: any) -> bool) -> bool", Params: []string{"predicate"}, Doc: "Whether `predicate` is true for every element (`true` for an empty array)."},
	"append":    {Label: "append(value: any) -> any[]", Params: []string{"value"}, Doc: "New array with `value` added at the end; the receiver is not mutated."},
	"join":      {Label: "join(separator: string) -> string", Params: []string{"separator"}, Doc: "Joins the elements with `separator`; non-string elements are formatted the way `log` renders them."},
	"unique":    {Label: "unique() -> any[]", Params: nil, Doc: "New array with deep-equal duplicates removed, keeping first occurrence order."},
	"enumerate": {Label: "enumerate() -> {index: number, value: any}[]", Params: nil, Doc: "New array pairing each element with its 0-based position, for `for (var pair in list.enumerate())` when the index is needed alongside the value."},
}

var objectMethodSigs = map[string]sig{
	"keys":   {Label: "keys() -> string[]", Params: nil, Doc: "Keys in stable (sorted) order."},
	"values": {Label: "values() -> any[]", Params: nil, Doc: "Values in the same order as `keys()`."},
	"get":    {Label: "get(key: string, default?: any) -> any", Params: []string{"key", "default"}, Doc: "The value at `key`, or `default` (or `null` when omitted) if the object has no such key — never raises on a missing field."},
}

// --- declared-construct methods ----------------------------------------

var memoryMethodSigs = map[string]sig{
	"set":    {Label: "set(key: string, value: any) -> any    |    set(values: object) -> object", Params: []string{"key", "value"}, Doc: "kv/json: writes an entry and returns the value. json also accepts a single object (bulk write)."},
	"get":    {Label: "get(key: string, default?: any) -> any", Params: []string{"key", "default"}, Doc: "kv/json: reads an entry, or `default` (or `null`). json keys may navigate nested values with `::` segments."},
	"append": {Label: "append(value: any) -> any", Params: []string{"value"}, Doc: "append_log: one text line (a string). jsonl: one JSON line (any value). Returns what was written."},
	"reset":  {Label: "reset() -> null", Params: nil, Doc: "Ephemeral `mem` only: clears the store."},
}

var agentMethodSigs = map[string]sig{
	"run": {
		Label:  "run(prompt: string | Prompt(...), schema?: string, skills?: [Name, ...], timeout?: duration) -> string",
		Params: []string{"prompt", "schema", "skills", "timeout"},
		Doc:    "Runs the agent. `prompt:` (required) is a string literal or a declared `prompt` template call. `schema:` (optional) is a string, usually `json.stringify({...})`. `skills:` (optional) selects, in order, a subset of the agent's declared `skills:` allow-list — each entry a bare declared `skill` name, never a string. `timeout:` (optional) overrides the agent's own per-attempt `timeout:` for this call (and its fallbacks) — a duration, duration string or number of seconds. Returns the model's response text.",
	},
}

var routerMethodSigs = map[string]sig{
	"run": {
		Label:  "run(prompt: string | Prompt(...), schema?: string, skills?: [Name, ...], timeout?: duration, ...inputs) -> string",
		Params: []string{"prompt", "schema", "skills", "timeout"},
		Doc:    "Picks one of the router's declared `agents` — its `on select` hook first, then the `decider` when select is absent or returns nothing — runs it with these same arguments, as that agent's own `.run(...)` would, and returns its response text. Besides the run arguments it accepts the inputs every one of its agents declares. Valid wherever an agent's `.run(...)` is, `spawn` included.",
	},
	"delegate": {
		Label:  "delegate(prompt: string | Prompt(...), schema?: string, skills?: [Name, ...], timeout?: duration, ...inputs) -> string",
		Params: []string{"prompt", "schema", "skills", "timeout"},
		Doc:    "The older name of `run(...)` on a router: same arguments, same result.",
	},
	"decide": {
		Label:  "decide(prompt: string | Prompt(...), ...) -> {agent: string, by: string}",
		Params: []string{"prompt"},
		Doc:    "Makes the decision `run(...)` would — the `on select` hook, then the `decider` when select returns nothing — without running the chosen agent. Returns `{agent, by}`: the agent's name and who chose it, `\"select\"` or `\"decider\"`. Never null: a router that cannot decide fails as its run would. The decider's call is made again by a `run(...)` that follows, unless the decider declares `cache:`.",
	},
	"select": {
		Label:  "select(prompt: string | Prompt(...), ...) -> string | null",
		Params: []string{"prompt"},
		Doc:    "Runs only the router's `on select` hook, never an agent, and returns the name it chose — `null` when it returned nothing (the decider would choose). Takes the arguments `run(...)` does, so a hook that reads its `call` parameter sees them. An error on a router without a select hook.",
	},
}

var pipelineMethodSigs = map[string]sig{
	"run": {
		Label:  "run(inputs?: object) -> {ok, state, executed, vars, error, step, break_reason, pause_reason, awaiting, awaiting_inputs}",
		Params: []string{"inputs"},
		Doc:    "Test-only: runs this pipeline/workflow's steps to completion (or to a break/pause/failure) in an isolated sandbox and reports the outcome — never raises for an outcome the workflow's own steps produced (fail()/break/pause), only for a problem with the call itself (unknown input, a `loop pipeline`/`loop workflow`). `state` is one of \"completed\", \"paused\", \"broke\", \"failed\"; a run paused on entering a stage whose inputs were not given reports them in `awaiting_inputs` ({stage, step, inputs}). Valid only inside a test's describe block.",
	},
}

// --- bare-name callables (no receiver) --------------------------------

var globalSigs = map[string]sig{
	"log":       {Label: "log(...values: any) -> null", Params: []string{"values"}, Doc: "Writes one space-joined line to stdout."},
	"fail":      {Label: "fail(...values: any) -> never", Params: []string{"values"}, Doc: "Raises an error whose message is the joined values. Catchable with `try/catch`; uncaught, it makes `mhl run` exit non-zero."},
	"pause":     {Label: "pause(reason?: any, decision?: Type) -> never | Type", Params: []string{"reason", "decision"}, Doc: "Suspends the run at this step for a human-in-the-loop hand-off — not a failure, not a completion. The checkpoint is kept; `mhl run --resume` / `run/resume {runId, arguments}` re-enters this step with the merged decision. `reason` rides in the run status. With `decision: T` (a declared `type`/`enum`, or string/number/bool) it is a gate: the run reports `awaiting` (T as JSON Schema), and a resume with a decision of type T (`--decision <json>`, `run/resume {decision}`) re-enters the step, where this call returns it — once: the next gate reached pauses again."},
	"complete":  {Label: "complete() -> never", Params: nil, Doc: "Ends the run in the normal \"completed\" state right here, regardless of what step (if any) is declared after this one — the only other way a pipeline reaches \"completed\" is running off the very end of the fully merged step list. Takes no arguments. This is what a convergence/terminal step should call instead of relying on being physically last, especially in a `partial` pipeline where the merged order depends on cross-file `import` order rather than one file's own layout."},
	"env":       {Label: "env(name: string, default?: string, sensitive?: bool) -> string", Params: []string{"name", "default", "sensitive"}, Doc: "Reads an OS environment variable. Returns `default` (or `\"\"` when no default is given) when unset. A value read from the environment is masked as `[REDACTED]` when the name looks like a credential (contains TOKEN, SECRET, PASSWORD, PASSWD, PASSPHRASE or CREDENTIAL, or KEY with API, ACCESS, PRIVATE, SECRET, CLIENT, ENCRYPT or SIGNING) and the value has 6+ characters and is not a number or bool word; `sensitive: true` masks it whatever its name and length. A default or a blank value is never masked. `name` and `default` may be passed by position or by name, `sensitive` by name only. In a `command`/`args`/extension-property position, only a call without a default is treated as a required credential (fail-closed when unset or blank + redacted), whatever `sensitive` says, except that `sensitive: false` leaves its value to the automatic rule (a required url stays readable); a default, by position or by name, opts out of the requirement on purpose."},
	"nameof":    {Label: "nameof(Name) -> string", Params: []string{"Name"}, Doc: "Returns a declared top-level name (an `agent`, `router`, `memory`, `tool`, `prompt`, `pipeline`/`workflow`, `extension`, `type`, or `enum`) as a string, validated to exist. `Name` must be a bare identifier, not a string or expression — e.g. `nameof(Billing)`, not `nameof(\"Billing\")`. Useful anywhere a declared name is needed as a string but a free-floating literal would risk a silent typo — most commonly a router's `on select(prompt) { return nameof(Billing) }`."},
	"type_of":   {Label: "type_of(value: any) -> string", Params: []string{"value"}, Doc: "The value's kind: `\"string\"`, `\"number\"`, `\"bool\"`, `\"array\"`, `\"object\"`, `\"null\"`, `\"enum\"`, `\"function\"`, or `\"task\"`."},
	"is_string": {Label: "is_string(value: any) -> bool", Params: []string{"value"}, Doc: "Whether `type_of(value) == \"string\"`."},
	"is_number": {Label: "is_number(value: any) -> bool", Params: []string{"value"}, Doc: "Whether `type_of(value) == \"number\"`."},
	"is_bool":   {Label: "is_bool(value: any) -> bool", Params: []string{"value"}, Doc: "Whether `type_of(value) == \"bool\"`."},
	"is_array":  {Label: "is_array(value: any) -> bool", Params: []string{"value"}, Doc: "Whether `type_of(value) == \"array\"`."},
	"is_object": {Label: "is_object(value: any) -> bool", Params: []string{"value"}, Doc: "Whether `type_of(value) == \"object\"`."},
	"is_null":   {Label: "is_null(value: any) -> bool", Params: []string{"value"}, Doc: "Whether `value` is `null`."},
	"is_enum":   {Label: "is_enum(value: any) -> bool", Params: []string{"value"}, Doc: "Whether `value` is an `enum` value (`type_of(value) == \"enum\"`)."},
}

var assertionSigs = map[string]sig{
	"are_equal":             {Label: "are_equal(actual: any, expected: any)", Params: []string{"actual", "expected"}, Doc: "Passes when `actual` deep-equals `expected`."},
	"are_not_equal":         {Label: "are_not_equal(a: any, b: any)", Params: []string{"a", "b"}, Doc: "Passes when `a` does not deep-equal `b`."},
	"not_equal":             {Label: "not_equal(a: any, b: any)", Params: []string{"a", "b"}, Doc: "Deprecated: `are_not_equal` under a second name — write `are_not_equal(a, b)`."},
	"is_true":               {Label: "is_true(value: bool)", Params: []string{"value"}, Doc: "Passes when `value` is `true`. A non-bool argument errors."},
	"is_false":              {Label: "is_false(value: bool)", Params: []string{"value"}, Doc: "Passes when `value` is `false`. A non-bool argument errors."},
	"is_null":               {Label: "is_null(value: any)", Params: []string{"value"}, Doc: "Passes when `value` is `null`."},
	"not_null":              {Label: "not_null(value: any)", Params: []string{"value"}, Doc: "Passes when `value` is not `null`."},
	"greater_than":          {Label: "greater_than(a: number, b: number)", Params: []string{"a", "b"}, Doc: "Passes when `a > b`."},
	"less_than":             {Label: "less_than(a: number, b: number)", Params: []string{"a", "b"}, Doc: "Passes when `a < b`."},
	"greater_than_or_equal": {Label: "greater_than_or_equal(a: number, b: number)", Params: []string{"a", "b"}, Doc: "Passes when `a >= b`."},
	"less_than_or_equal":    {Label: "less_than_or_equal(a: number, b: number)", Params: []string{"a", "b"}, Doc: "Passes when `a <= b`."},
	"includes":              {Label: "includes(array: any[], value: any)", Params: []string{"array", "value"}, Doc: "Passes when `array` contains a deep-equal `value`."},
	"incomplete":            {Label: "incomplete(reason?: any)", Params: []string{"reason"}, Doc: "Marks the enclosing `describe` as skipped/pending. Never fails."},
}

// signatureForMethod resolves a `receiver.method` call's signature from the
// receiver symbol (a native namespace, a declared agent/memory/extension, a
// typed variable, or — via toolMethodSig — a user-declared `tool`'s own
// method, read straight from its real Params/Returns rather than from a
// hand-written table, since there's no way to hand-write one for a name
// nobody but this program declares).
func signatureForMethod(path, text string, s symbol, method string) (sig, bool) {
	switch s.Kind {
	case symNative:
		x, ok := nativeSigs[s.Name+"."+method]
		return x, ok
	case symString:
		return lookupValueMethod(stringMethodSigs, method)
	case symArray:
		return lookupValueMethod(arrayMethodSigs, method)
	case symObject:
		return lookupValueMethod(objectMethodSigs, method)
	case symNumber:
		return lookupValueMethod(numberMethodSigs, method)
	case symMemory:
		return memorySig(path, text, s.Name, method)
	case symExtension:
		x, ok := extensionMethodSigs(path, s.ExtKind, s.ExtProvider)[method]
		return x, ok
	case symAgent:
		return agentRunSig(path, text, s.Name, method)
	case symRouter:
		x, ok := routerMethodSigs[method]
		return x, ok
	case symPipeline:
		x, ok := pipelineMethodSigs[method]
		return x, ok
	case symTool:
		return toolMethodSig(path, text, s.Name, method)
	default:
		return sig{}, false
	}
}

// lookupValueMethod checks a value-kind's own method table first, then the
// size()/is_empty() common set every value kind shares.
func lookupValueMethod(own map[string]sig, method string) (sig, bool) {
	if s, ok := own[method]; ok {
		return s, true
	}
	s, ok := commonMethodSigs[method]
	return s, ok
}

// signatureForBareCall resolves a call with no receiver — a global builtin
// (log/fail/env), a test assertion, or — via promptCallSig — a
// user-declared `prompt Name(...)` call, read from its real Params the
// same way toolMethodSig does for a tool method.
func signatureForBareCall(path, text, name string) (sig, bool) {
	if s, ok := globalSigs[name]; ok {
		return s, true
	}
	if s, ok := assertionSigs[name]; ok {
		return s, true
	}
	return promptCallSig(path, text, name)
}
