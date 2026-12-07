package interpreter

import (
	"github.com/mh-language/mhl-core-runtime/internal/features/auth"
	"github.com/mh-language/mhl-core-runtime/internal/lang/ast"
)

// requireCredentials fails closed on every credential reference in expr
// (ast.CredentialReferences) before a declaration property using it is
// evaluated: an extension property, an agent's command/args/cwd/log/env.
// Each must resolve to a non-blank value. Its value is registered for
// redaction (auth.Resolve), unless the program wrote `env("KEY", sensitive:
// false)`: then it is masked only as any env() read is, when the name looks
// like a credential (auth.ResolvePlain).
func requireCredentials(expr *ast.Expr) error {
	for _, ref := range ast.CredentialReferences(expr) {
		resolve := auth.Resolve
		if !ref.Masked {
			resolve = auth.ResolvePlain
		}
		if _, err := resolve(ref.Ref); err != nil {
			return err
		}
	}
	return nil
}
