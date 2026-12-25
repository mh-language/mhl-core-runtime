package telemetry

// Key names a span attribute.
type Key string

// Attr is one span attribute: a string, an int or a bool.
type Attr struct {
	Key   Key
	Value any
}

// String is the attribute k = v.
func (k Key) String(v string) Attr { return Attr{k, v} }

// Int is the attribute k = v.
func (k Key) Int(v int) Attr { return Attr{k, v} }

// Bool is the attribute k = v.
func (k Key) Bool(v bool) Attr { return Attr{k, v} }

// Attribute keys of mhl spans. A span carries names, counts and outcomes, never
// a prompt, a response, an argument value or a caller's principal: those can
// hold private data that redaction does not know about.
const (
	// Run span ("mhl.run <workflow>").
	Workflow   = Key("mhl.workflow")
	Kind       = Key("mhl.workflow.kind") // "pipeline" | "workflow"
	SessionID  = Key("mhl.session_id")
	Resumed    = Key("mhl.resumed")
	State      = Key("mhl.run.state") // "completed" | "broke" | "paused" | "failed"
	Iterations = Key("mhl.loop.iterations")

	// Step span ("mhl.step <step>").
	Step       = Key("mhl.step")
	Stage      = Key("mhl.stage")
	StepIndex  = Key("mhl.step.index")
	StepStatus = Key("mhl.step.status") // "ok" | "break" | "pause" | "complete" | "goto" | "failed"
	GotoTarget = Key("mhl.step.goto")

	// Agent call span ("mhl.agent <agent>") and its attempts
	// ("mhl.agent.attempt").
	Agent      = Key("mhl.agent")
	Engine     = Key("mhl.agent.engine")
	AnsweredBy = Key("mhl.agent.answered_by") // the fallback leg that answered
	Leg        = Key("mhl.agent.leg")         // the agent this attempt ran: the primary or a fallback
	Attempt    = Key("mhl.agent.attempt")     // 1-based, per leg
	CacheHit   = Key("mhl.agent.cache_hit")
	// SandboxImage is the container image a sandboxed agent attempt or
	// cmd.exec ran in (`sandbox: { image }`).
	SandboxImage = Key("mhl.sandbox.image")
	// A model engine's attempt (`engine: Name`, an extension model): the
	// tokens its provider reported and the model turns it took.
	InputTokens  = Key("mhl.agent.input_tokens")
	OutputTokens = Key("mhl.agent.output_tokens")
	Turns        = Key("mhl.agent.turns")

	// Router decision span ("mhl.router <router>"): one per `Router.run(...)`
	// — the agent call it makes is its child — or `Router.decide(...)`. The
	// prompt it decided on is never recorded.
	Router      = Key("mhl.router")
	RouterAgent = Key("mhl.router.agent") // the agent chosen
	RouterBy    = Key("mhl.router.by")    // "select" | "decider"

	// Tool call span ("mhl.tool <Tool.method>"), a child of the attempt: one
	// per tool a model engine's model called. Its arguments and result are
	// never recorded.
	Tool = Key("mhl.tool")

	// Guard check span ("mhl.guard"), a child of the agent call: one per
	// check of the agent's `guard`. The text checked and the reason of a
	// refusal are never recorded here.
	GuardPhase  = Key("mhl.guard.phase") // "input" or "output"
	GuardCheck  = Key("mhl.guard.check") // Tool.method, or #n (1-based)
	GuardPassed = Key("mhl.guard.passed")

	// Eval span ("mhl.eval <eval>", `mhl eval`) and one child per run of a
	// case ("mhl.eval.run"). Neither records a case, an output or a score.
	Eval       = Key("mhl.eval")
	EvalCase   = Key("mhl.eval.case")   // 1-based
	EvalRepeat = Key("mhl.eval.repeat") // 1-based

	// Native op span ("mhl.op <namespace.op>") and extension call span
	// ("mhl.extension <Name>.<method>").
	Op            = Key("mhl.op")
	Extension     = Key("mhl.extension")
	ExtensionKind = Key("mhl.extension.kind")
	Method        = Key("mhl.extension.method")
)
