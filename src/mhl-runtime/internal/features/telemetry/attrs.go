package telemetry

import "go.opentelemetry.io/otel/attribute"

// Attribute keys of mhl spans. A span carries names, counts and outcomes, never
// a prompt, a response, an argument value or a caller's principal: those can
// hold private data that redaction does not know about.
const (
	// Run span ("mhl.run <workflow>").
	Workflow   = attribute.Key("mhl.workflow")
	Kind       = attribute.Key("mhl.workflow.kind") // "pipeline" | "workflow"
	SessionID  = attribute.Key("mhl.session_id")
	Resumed    = attribute.Key("mhl.resumed")
	State      = attribute.Key("mhl.run.state") // "completed" | "broke" | "paused" | "failed"
	Iterations = attribute.Key("mhl.loop.iterations")

	// Step span ("mhl.step <step>").
	Step       = attribute.Key("mhl.step")
	Stage      = attribute.Key("mhl.stage")
	StepIndex  = attribute.Key("mhl.step.index")
	StepStatus = attribute.Key("mhl.step.status") // "ok" | "break" | "pause" | "complete" | "goto" | "failed"
	GotoTarget = attribute.Key("mhl.step.goto")

	// Agent call span ("mhl.agent <agent>") and its attempts
	// ("mhl.agent.attempt").
	Agent      = attribute.Key("mhl.agent")
	Engine     = attribute.Key("mhl.agent.engine")
	AnsweredBy = attribute.Key("mhl.agent.answered_by") // the fallback leg that answered
	Leg        = attribute.Key("mhl.agent.leg")         // the agent this attempt ran: the primary or a fallback
	Attempt    = attribute.Key("mhl.agent.attempt")     // 1-based, per leg
	CacheHit   = attribute.Key("mhl.agent.cache_hit")

	// Native op span ("mhl.op <namespace.op>") and extension call span
	// ("mhl.extension <Name>.<method>").
	Op            = attribute.Key("mhl.op")
	Extension     = attribute.Key("mhl.extension")
	ExtensionKind = attribute.Key("mhl.extension.kind")
	Method        = attribute.Key("mhl.extension.method")
)
