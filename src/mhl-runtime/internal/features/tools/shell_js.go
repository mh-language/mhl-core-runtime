package tools

import (
	"context"
	"fmt"
	"io"
	"strings"
)

// Exec supplies the playground's in-process echo adapter. Browser builds
// have no facility for starting a subprocess.
func (c Cmd) Exec(ctx context.Context, name string, args ...string) (Result, error) {
	if ctx != nil && ctx.Err() != nil {
		return Result{}, ctx.Err()
	}
	if name != "echo" || c.Dir != "" || c.Stdin != "" || !c.Env.IsZero() {
		return Result{}, fmt.Errorf("tools: %q requires the local MHL CLI; the browser only supports the echo example adapter", name)
	}
	result := Result{Stdout: strings.Join(args, " ") + "\n"}
	if c.Stdout != nil {
		_, err := io.WriteString(c.Stdout, result.Stdout)
		return result, err
	}
	return result, nil
}
