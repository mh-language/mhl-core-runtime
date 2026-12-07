package a2aserver

import (
	"bytes"
	"io"
	"sync"
)

// taskLog is the writer one task's run writes its output to (execsvc.Request.Out:
// the `session:`/`step:` progress lines and whatever log(), log.* or a trace
// writes). Each line reaches w prefixed with "[<skill> task=<id>] ", so the
// lines of concurrent tasks can be told apart. Output is cut into whole lines
// before it is written, and every task's taskLog shares one mutex
// (server.outMu), so a line goes out in a single Write and never interleaves
// with another task's. Redaction has already happened: the interpreter masks
// a line before it writes it.
type taskLog struct {
	mu     *sync.Mutex
	w      io.Writer
	prefix string
	buf    []byte // the current partial line, guarded by mu
}

func newTaskLog(mu *sync.Mutex, w io.Writer, skill, taskID string) *taskLog {
	return &taskLog{mu: mu, w: w, prefix: "[" + skill + " task=" + taskID + "] "}
}

// Write never fails: a log sink that cannot be written to (a closed stdout)
// must not fail the task whose output it carries.
func (l *taskLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.buf = append(l.buf, p...)
	for {
		i := bytes.IndexByte(l.buf, '\n')
		if i < 0 {
			break
		}
		l.emit(l.buf[:i])
		l.buf = l.buf[i+1:]
	}
	return len(p), nil
}

// Flush writes a last line that never got its newline. runTask calls it once
// the run has returned, before the task is marked terminal.
func (l *taskLog) Flush() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.buf) > 0 {
		l.emit(l.buf)
		l.buf = nil
	}
}

func (l *taskLog) emit(line []byte) {
	out := make([]byte, 0, len(l.prefix)+len(line)+1)
	out = append(out, l.prefix...)
	out = append(out, line...)
	out = append(out, '\n')
	_, _ = l.w.Write(out)
}
