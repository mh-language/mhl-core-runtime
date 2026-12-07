package a2aserver

import (
	"bytes"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"testing"
)

// A taskLog writes whole lines only, each prefixed, and Flush writes a last
// line that never got its newline.
func TestTaskLogPrefixesWholeLines(t *testing.T) {
	var mu sync.Mutex
	var buf bytes.Buffer
	l := newTaskLog(&mu, &buf, "Echo", "t1")

	l.Write([]byte("par"))
	if buf.Len() != 0 {
		t.Fatalf("a partial line was written: %q", buf.String())
	}
	l.Write([]byte("tial\nsecond\nthi"))
	l.Write([]byte("rd"))
	l.Flush()
	l.Flush() // nothing left: writes nothing

	want := "[Echo task=t1] partial\n[Echo task=t1] second\n[Echo task=t1] third\n"
	if buf.String() != want {
		t.Fatalf("output = %q, want %q", buf.String(), want)
	}
}

// Two tasks writing at once through one shared mutex never interleave inside
// a line, even when each line reaches the writer in pieces.
func TestTaskLogConcurrentTasksKeepLinesWhole(t *testing.T) {
	var mu sync.Mutex
	var buf bytes.Buffer
	const n = 200
	var wg sync.WaitGroup
	for _, id := range []string{"a", "b"} {
		l := newTaskLog(&mu, &buf, "Echo", id)
		wg.Go(func() {
			for i := range n {
				fmt.Fprintf(l, "line %s-", id)
				fmt.Fprintf(l, "%d\n", i)
			}
			l.Flush()
		})
	}
	wg.Wait()

	lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	if len(lines) != 2*n {
		t.Fatalf("got %d lines, want %d", len(lines), 2*n)
	}
	whole := regexp.MustCompile(`^\[Echo task=([ab])\] line ([ab])-\d+$`)
	for _, line := range lines {
		m := whole.FindStringSubmatch(line)
		if m == nil || m[1] != m[2] {
			t.Fatalf("interleaved or unprefixed line %q", line)
		}
	}
}
