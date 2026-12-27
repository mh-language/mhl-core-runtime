package mcpserver

import (
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/mh-language/mhl-core-runtime/internal/engine/runtime"
)

// metaRun is the `_meta` key this server's own additions sit under, in a
// tools/call result (a paused run) and in a progress notification.
const metaRun = "mhl.run"

// progressToken returns params._meta.progressToken — the standard MCP way a
// caller asks for progress on one request — as the raw JSON it was sent as,
// or nil when absent. The spec allows a string or an integer; anything else
// is ignored, like a missing token.
func progressToken(params json.RawMessage) json.RawMessage {
	var p struct {
		Meta struct {
			Token json.RawMessage `json:"progressToken"`
		} `json:"_meta"`
	}
	if len(params) == 0 || json.Unmarshal(params, &p) != nil || len(p.Meta.Token) == 0 {
		return nil
	}
	var s string
	if json.Unmarshal(p.Meta.Token, &s) == nil {
		return p.Meta.Token
	}
	var n int64
	if json.Unmarshal(p.Meta.Token, &n) == nil {
		return p.Meta.Token
	}
	return nil
}

// toolProgress turns the steps of one tools/call into MCP
// `notifications/progress` messages: one as each step starts and one as it
// ends. `progress` counts the notifications sent (the spec asks for a value
// that only grows, and a `goto` or a loop revisits steps); `total` is given
// while the count has not passed two per declared step. What happened is in
// `message` for a person and in `_meta["mhl.run"]` for a program, shaped like
// the step_start/step_end events of `mhl run --format jsonl` minus the error
// text, which may quote a resolved secret (the call's own result carries it,
// redacted).
//
// Safe for concurrent use: the branches of a `parallel` group report at once.
type toolProgress struct {
	mu      sync.Mutex
	token   json.RawMessage
	send    func(*rpcMsg)
	stageOf map[string]string
	sent    int
	total   int
}

func newToolProgress(token json.RawMessage, send func(*rpcMsg), p runtime.Pipeline) *toolProgress {
	return &toolProgress{token: token, send: send, stageOf: p.StageOf, total: 2 * len(p.Steps)}
}

func (t *toolProgress) emit(message string, event map[string]any) {
	if stage := t.stageOf[event["step"].(string)]; stage != "" {
		event["stage"] = stage
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.sent++
	params := map[string]any{
		"progressToken": t.token,
		"progress":      t.sent,
		"message":       message,
		"_meta":         map[string]any{metaRun: event},
	}
	if t.sent <= t.total {
		params["total"] = t.total
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return
	}
	t.send(&rpcMsg{Method: "notifications/progress", Params: raw})
}

// stepStart is an execsvc.Request.OnStep.
func (t *toolProgress) stepStart(step string, index, total int) {
	t.emit(fmt.Sprintf("step %s started", step), map[string]any{"type": "step_start", "step": step, "index": index, "total": total})
}

// stepEnd is an execsvc.Request.OnStepEnd.
func (t *toolProgress) stepEnd(step string, index int, status, target string, _ error, elapsed time.Duration) {
	event := map[string]any{"type": "step_end", "step": step, "index": index, "status": status, "ms": elapsed.Milliseconds()}
	message := fmt.Sprintf("step %s: %s", step, status)
	if target != "" {
		event["target"] = target
		message += " " + target
	}
	t.emit(message, event)
}
