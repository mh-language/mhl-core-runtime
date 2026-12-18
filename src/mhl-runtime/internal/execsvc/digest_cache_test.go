package execsvc

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/mh-language/mhl-core-runtime/internal/engine/runtime"
)

// The cached digest is the one DefinitionDigest computes, before and after
// runs of the program (a run must not change the AST it was loaded from),
// and a cache never answers for a program it does not belong to.
func TestDigestCacheMatchesTheDefinitionDigestAcrossRuns(t *testing.T) {
	dir := t.TempDir()
	src := `tool Somar { mais(a: int, b: int): int -> a + b }
workflow Conta {
    input n: int = 1
    step A {
        var x = Somar.mais(n, 2)
        log("x=${x}")
    }
}
workflow Outra { step B { log("b") } }
`
	if err := os.WriteFile(filepath.Join(dir, "conta.mh"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	wfs, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	w := wfs["Conta"]
	if w.Digests == nil {
		t.Fatal("a loaded Workflow has no DigestCache")
	}
	want := runtime.DefinitionDigest(w.Program, "Conta")
	if got := w.Digests.digest(w.Program, "Conta"); got != want {
		t.Fatalf("cached %s, want %s", got, want)
	}
	for i := 0; i < 3; i++ {
		if _, err := Run(Request{Program: w.Program, File: w.File, Workflow: w.Name, Inputs: map[string]any{"n": float64(i)}, BaseDir: t.TempDir(), Digests: w.Digests}); err != nil {
			t.Fatal(err)
		}
	}
	if again := runtime.DefinitionDigest(w.Program, "Conta"); again != want {
		t.Fatalf("the digest changed after runs: %s, want %s", again, want)
	}
	if got := w.Digests.digest(w.Program, "Conta"); got != want {
		t.Fatalf("cached %s after runs, want %s", got, want)
	}
	// Per pipeline name, and a nil cache still computes.
	if got, want := w.Digests.digest(w.Program, "Outra"), runtime.DefinitionDigest(w.Program, "Outra"); got != want {
		t.Fatalf("Outra: cached %s, want %s", got, want)
	}
	var none *DigestCache
	if got := none.digest(w.Program, "Conta"); got != want {
		t.Fatalf("nil cache: %s, want %s", got, want)
	}
	// Another program (a reload) is never answered from this cache. The
	// reload adds a shared declaration, which every workflow's digest
	// covers, so a cache that answered for it would return a stale digest.
	if err := os.WriteFile(filepath.Join(dir, "conta.mh"), []byte(src+"\ntool Mais { um(): int -> 1 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	reloaded, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	fresh := runtime.DefinitionDigest(reloaded["Conta"].Program, "Conta")
	if fresh == want {
		t.Fatal("the reloaded program should have another digest")
	}
	if got := w.Digests.digest(reloaded["Conta"].Program, "Conta"); got != fresh {
		t.Fatalf("reloaded program: %s, want %s", got, fresh)
	}
}
