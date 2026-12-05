package lsp

import "github.com/mh-language/mhl-core-runtime/internal/extension"

// queueExtension is a spec-only built-in the LSP tests resolve the `queue`
// kind to: the runtime ships no built-in extension, and what completion and
// signature help read is the serving extension's DeclarationSpec, whichever
// extension that is (a locked one is covered by
// TestCompletionExtensionMembersFromProjectLockedExtension).
type queueExtension struct{}

func (queueExtension) ID() string      { return "test.queue" }
func (queueExtension) Version() string { return "0.0.1" }
func (queueExtension) Declarations() []extension.DeclarationSpec {
	return []extension.DeclarationSpec{{
		Kind:          "queue",
		Documentation: "A test message queue.",
		Properties: []extension.PropertySpec{
			{Name: "url", Type: "string", Required: true, Documentation: "The broker's URL."},
			{Name: "headers", Type: "object", Documentation: "HTTP headers sent on every call."},
			{Name: "mode", Type: "string", Values: []string{"fifo", "lifo"}},
		},
		Methods: []extension.MethodSpec{
			{
				Name:          "push",
				Signature:     "push(message: string, priority?: number): string",
				Documentation: "Pushes a message; returns its id.",
				Params: []extension.ParamSpec{
					{Name: "message", Type: "string"},
					{Name: "priority", Type: "number", Optional: true, Documentation: "Higher pops first; the default is 0."},
				},
				Returns: "string",
			},
			{Name: "pop", Signature: "pop(): any", Returns: "any"},
			{Name: "peek", Signature: "peek(): any", Returns: "any"},
		},
	}}
}
func (queueExtension) Validate(extension.Declaration) []extension.Diagnostic { return nil }
func (queueExtension) Bind(extension.Declaration, extension.HostContext) (extension.Instance, error) {
	return nil, nil
}

func init() { extension.RegisterBuiltin(queueExtension{}) }
