package execsvc

import (
	"sync"

	"github.com/mh-language/mhl-core-runtime/internal/engine/runtime"
	"github.com/mh-language/mhl-core-runtime/internal/lang/ast"
)

// DigestCache memoizes runtime.DefinitionDigest for one loaded program, per
// pipeline name. A server loads each program once and runs it many times,
// and the digest hashes the whole AST by reflection: for a read-only
// workflow of ~2k lines with its imports it was ~95% of the run (0.36 s of
// 0.38 s on an M-series Mac, ~1.4 s on Windows). The AST does not change
// once loaded, so neither does the digest.
//
// A nil *DigestCache computes the digest on every call, as before; so does
// a call for a program other than the one the cache first saw.
type DigestCache struct {
	mu   sync.Mutex
	prog *ast.Program
	m    map[string]string
}

func (c *DigestCache) digest(prog *ast.Program, pipeline string) string {
	if c == nil {
		return runtime.DefinitionDigest(prog, pipeline)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.prog == nil {
		c.prog = prog
	}
	if c.prog != prog {
		return runtime.DefinitionDigest(prog, pipeline)
	}
	if d, ok := c.m[pipeline]; ok {
		return d
	}
	d := runtime.DefinitionDigest(prog, pipeline)
	if c.m == nil {
		c.m = map[string]string{}
	}
	c.m[pipeline] = d
	return d
}
