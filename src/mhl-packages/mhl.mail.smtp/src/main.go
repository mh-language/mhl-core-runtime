// mhl-mail-smtp is the official `mail`-kind mhl extension for SMTP: a
// workflow sends e-mail through a relay or a provider's submission endpoint.
//
//	extension mail Notify from "mhl.mail.smtp" {
//	    host: "smtp.example.com"
//	    username: env("SMTP_USER")
//	    password: env("SMTP_PASSWORD")
//	    from: "Builds <builds@example.com>"
//	    allowed_recipients: ["*@example.com"]
//	}
//
//	workflow Report {
//	    step Send {
//	        Notify.send(to: ["team@example.com"], subject: "Nightly", text: "All green.")
//	    }
//	}
//
// Two operations: send(to, subject, text, ...) and verify(). Each opens its
// own connection, so the process keeps no state between calls.
//
// The wire contract with the host is the extension protocol (API "1"):
// newline-delimited JSON-RPC on stdin/stdout. Calls run concurrently; the
// "cancel" capability is advertised, so the host's `$/cancel {id}` closes that
// call's connection.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sync"
)

const (
	extID      = "mhl.mail.smtp"
	extVersion = "0.1.1"
	apiVersion = "1"
)

// inMsg is one line the host sends: a request (id + method) or a
// notification (method, no id).
type inMsg struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
}

// outMsg is one line this extension sends: the reply to a request.
type outMsg struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Result any             `json:"result,omitempty"`
	Error  *wireErr        `json:"error,omitempty"`
}

type wireErr struct {
	Message string `json:"message"`
	Code    string `json:"code,omitempty"`
}

// callParams is a host `call`: the declaration it is made on, the operation
// and its arguments.
type callParams struct {
	Declaration declaration                `json:"declaration"`
	Operation   string                     `json:"operation"`
	Args        []json.RawMessage          `json:"args"`
	NamedArgs   map[string]json.RawMessage `json:"named_args"`
}

type declaration struct {
	Kind  string     `json:"kind"`
	Name  string     `json:"name"`
	Props []property `json:"props"`
}

type property struct {
	Name  string          `json:"name"`
	Value json.RawMessage `json:"value"`
}

// arg returns the argument given by name, else the one at position pos; ok
// is false when the call gave neither, or gave null.
func (p callParams) arg(name string, pos int) (json.RawMessage, bool) {
	raw, ok := p.NamedArgs[name]
	if !ok && pos >= 0 && pos < len(p.Args) {
		raw, ok = p.Args[pos], true
	}
	if !ok || string(bytes.TrimSpace(raw)) == "null" {
		return nil, false
	}
	return raw, true
}

func main() {
	serve(os.Stdin, os.Stdout)
}

// serve answers the host on in/out until a shutdown notification or the end
// of in, then cancels whatever is still running and waits for it.
func serve(in io.Reader, out io.Writer) {
	base, stop := context.WithCancel(context.Background())
	defer stop()

	var outMu sync.Mutex
	reply := func(id json.RawMessage, result any, err error) {
		m := outMsg{ID: id, Result: result}
		if err != nil {
			m = outMsg{ID: id, Error: &wireErr{Message: err.Error()}}
		}
		line, encErr := json.Marshal(m)
		if encErr != nil {
			line, _ = json.Marshal(outMsg{ID: id, Error: &wireErr{Message: "encoding result: " + encErr.Error()}})
		}
		outMu.Lock()
		defer outMu.Unlock()
		_, _ = out.Write(append(line, '\n'))
	}

	var (
		mu       sync.Mutex
		inflight = map[string]context.CancelFunc{}
		wg       sync.WaitGroup
	)
	r := bufio.NewReader(in)
	for {
		line, readErr := r.ReadBytes('\n')
		if line = bytes.TrimSpace(line); len(line) > 0 {
			var msg inMsg
			if json.Unmarshal(line, &msg) == nil {
				if msg.Method == "shutdown" {
					break
				}
				switch msg.Method {
				case "initialize":
					reply(msg.ID, map[string]any{
						"api_version":  apiVersion,
						"extension":    map[string]string{"id": extID, "version": extVersion},
						"capabilities": []string{"cancel"},
					}, nil)
				case "call":
					var p callParams
					if err := json.Unmarshal(msg.Params, &p); err != nil {
						reply(msg.ID, nil, fmt.Errorf("bad call params: %w", err))
						break
					}
					key := string(msg.ID)
					ctx, cancel := context.WithCancel(base)
					mu.Lock()
					inflight[key] = cancel
					mu.Unlock()
					wg.Add(1)
					go func(id json.RawMessage) {
						defer wg.Done()
						res, err := operation(ctx, p)
						mu.Lock()
						delete(inflight, key)
						mu.Unlock()
						cancel()
						reply(id, res, err)
					}(msg.ID)
				case "$/cancel":
					var c struct {
						ID json.RawMessage `json:"id"`
					}
					if json.Unmarshal(msg.Params, &c) == nil {
						mu.Lock()
						cancel := inflight[string(c.ID)]
						mu.Unlock()
						if cancel != nil {
							cancel()
						}
					}
				default:
					if len(msg.ID) > 0 {
						reply(msg.ID, nil, fmt.Errorf("unknown method %q", msg.Method))
					}
				}
			}
		}
		if readErr != nil {
			break
		}
	}
	stop()
	wg.Wait()
}

// operation runs one call.
func operation(ctx context.Context, p callParams) (any, error) {
	switch p.Operation {
	case "send", "verify":
	default:
		return nil, fmt.Errorf("unknown operation %q: this extension serves send and verify", p.Operation)
	}
	cfg, err := readConfig(p.Declaration)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, cfg.Timeout)
	defer cancel()

	if p.Operation == "verify" {
		info, err := verify(ctx, cfg)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"ok": true, "host": cfg.Host, "port": cfg.Port,
			"tls": info.TLS, "auth": info.Auth, "max_size": info.maxSize(),
		}, nil
	}

	msg, err := readMessage(cfg, p)
	if err != nil {
		return nil, err
	}
	data, err := msg.build()
	if err != nil {
		return nil, err
	}
	recipients := msg.recipients()
	response, err := deliver(ctx, cfg, msg.From.Address, recipients, data)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"message_id": msg.MessageID,
		"recipients": recipients,
		"response":   response,
	}, nil
}
