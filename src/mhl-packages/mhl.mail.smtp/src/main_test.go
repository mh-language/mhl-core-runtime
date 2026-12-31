package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// props is a declaration's properties; a test's base is a server on this
// machine that anyone at example.com may be written to through.
type props map[string]any

func decl(t *testing.T, s *fakeServer, over props) declaration {
	t.Helper()
	base := props{
		"from":               "Builds <builds@example.com>",
		"allowed_recipients": []string{"*@example.com"},
	}
	if s != nil {
		base["host"], base["port"] = s.host, s.port
	} else {
		base["host"] = "smtp.example.com"
	}
	for k, v := range over {
		if v == nil {
			delete(base, k)
		} else {
			base[k] = v
		}
	}
	d := declaration{Kind: "mail", Name: "Notify"}
	for k, v := range base {
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		d.Props = append(d.Props, property{Name: k, Value: raw})
	}
	return d
}

func call(t *testing.T, d declaration, op string, named props) callParams {
	t.Helper()
	p := callParams{Declaration: d, Operation: op, NamedArgs: map[string]json.RawMessage{}}
	for k, v := range named {
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		p.NamedArgs[k] = raw
	}
	return p
}

func run(t *testing.T, p callParams) (map[string]any, error) {
	t.Helper()
	res, err := operation(context.Background(), p)
	if err != nil {
		return nil, err
	}
	return res.(map[string]any), nil
}

func wantErr(t *testing.T, err error, part string) {
	t.Helper()
	if err == nil {
		t.Fatalf("no error; want one with %q", part)
	}
	if !strings.Contains(err.Error(), part) {
		t.Fatalf("error %q does not say %q", err, part)
	}
}

func basic() props {
	return props{"to": []string{"team@example.com"}, "subject": "Nightly", "text": "All green."}
}

func TestConfigRules(t *testing.T) {
	cases := []struct {
		name string
		over props
		want string
	}{
		{"no host", props{"host": nil}, "host is required"},
		{"host with a scheme", props{"host": "smtp://x"}, "without a scheme"},
		{"no allowed_recipients", props{"allowed_recipients": nil}, "allowed_recipients is required"},
		{"empty allowed_recipients", props{"allowed_recipients": []string{}}, "allowed_recipients is required"},
		{"a loose pattern", props{"allowed_recipients": []string{"*example.com"}}, "is not an address"},
		{"a pattern with a wildcard name", props{"allowed_recipients": []string{"a*@example.com"}}, "is not an address"},
		{"username alone", props{"username": "u"}, "go together"},
		{"password alone", props{"password": "p"}, "go together"},
		{"bad tls", props{"tls": "ssl"}, "tls must be one of"},
		{"bad port", props{"port": 70000}, "port must be"},
		{"bad timeout", props{"timeout": "soon"}, "not a duration"},
		{"bad from", props{"from": "not an address"}, "is not an address"},
		{"bad helo", props{"helo": "a b"}, "helo must be"},
		{"unknown property", props{"api_key": "x"}, "unknown property"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := readConfig(decl(t, nil, c.over))
			wantErr(t, err, c.want)
		})
	}

	for mode, port := range map[string]int{"starttls": 587, "implicit": 465, "none": 25} {
		cfg, err := readConfig(decl(t, nil, props{"tls": mode}))
		if err != nil || cfg.Port != port {
			t.Errorf("tls %s: port %d, err %v; want %d", mode, cfg.Port, err, port)
		}
	}
	cfg, err := readConfig(decl(t, nil, props{"port": "2525", "timeout": float64(5 * time.Second)}))
	if err != nil || cfg.Port != 2525 || cfg.Timeout != 5*time.Second {
		t.Errorf("port %d, timeout %s, err %v", cfg.Port, cfg.Timeout, err)
	}
}

func TestAllowedRecipients(t *testing.T) {
	cfg := config{Allowed: []string{"*@example.com", "*@*.corp.test", "ana@other.org"}}
	for addr, want := range map[string]bool{
		"team@example.com":          true,
		"Team@EXAMPLE.com":          true,
		"x@sub.example.com":         false,
		"x@notexample.com":          false,
		"x@example.com.evil.org":    false,
		"x@a.corp.test":             true,
		"x@a.b.corp.test":           true,
		"x@corp.test":               false,
		"x@evilcorp.test":           false,
		"ana@other.org":             true,
		"bob@other.org":             false,
		"example.com":               false,
		"x@example.com@evil.org":    false,
		"evil.org@x@example.com":    true, // never reaches here: parseAddress refuses it
		"x@":                        false,
		"":                          false,
		"x@other.org\n@example.com": true, // idem
	} {
		if got := cfg.allows(addr); got != want {
			t.Errorf("allows(%q) = %v, want %v", addr, got, want)
		}
	}
	if !(config{Allowed: []string{"*"}}).allows("anyone@anywhere.net") {
		t.Error(`"*" does not allow everyone`)
	}
}

func TestPasswordNeedsAnEncryptedOrLocalConnection(t *testing.T) {
	for _, c := range []struct {
		host, tls string
		want      bool
	}{
		{"smtp.example.com", "starttls", true},
		{"smtp.example.com", "implicit", true},
		{"smtp.example.com", "none", false},
		{"10.0.0.5", "none", false},
		{"localhost", "none", true},
		{"127.0.0.1", "none", true},
		{"::1", "none", true},
	} {
		if got := (config{Host: c.host, TLS: c.tls}).secure(); got != c.want {
			t.Errorf("%s with tls %s: secure = %v, want %v", c.host, c.tls, got, c.want)
		}
	}
}

func TestSendRefusesBeforeConnecting(t *testing.T) {
	// The host does not resolve: a case that got as far as connecting would
	// fail with another message.
	d := decl(t, nil, props{"host": "host.invalid"})
	cases := []struct {
		name string
		over props
		want string
	}{
		{"recipient outside the list", props{"to": []string{"x@evil.org"}}, "is not a recipient Notify allows"},
		{"cc outside the list", props{"cc": []string{"x@evil.org"}}, "is not a recipient Notify allows"},
		{"bcc outside the list", props{"bcc": []string{"x@evil.org"}}, "is not a recipient Notify allows"},
		{"subject with a line break", props{"subject": "Hi\r\nBcc: x@evil.org"}, "subject is one line"},
		{"subject with a control character", props{"subject": "Hi\x00"}, "control character"},
		{"address with a line break", props{"to": []string{"team@example.com\r\nBcc: x@evil.org"}}, "line break"},
		{"reply_to with a line break", props{"reply_to": "a@example.com\nX: y"}, "line break"},
		{"from with a line break", props{"from": "a@example.com\r\nX: y"}, "line break"},
		{"quoted local part", props{"to": []string{`"a b"@example.com`}}, "plain ASCII"},
		{"not an address", props{"to": []string{"team"}}, "is not an address"},
		{"no recipient", props{"to": []string{}}, "no recipient"},
		{"no body", props{"text": ""}, "no body"},
		{"message_id with a space", props{"message_id": "run 42"}, "is not an id"},
		{"message_id with a line break", props{"message_id": "a\r\nX: y"}, "is not an id"},
		{"missing attachment", props{"attachments": []string{"nope.txt"}}, "attachment nope.txt"},
		{"attachment is a directory", props{"attachments": []string{"."}}, "is not a file"},
		{"a misspelt argument", props{"atachments": []string{"x"}}, `unknown argument "atachments"`},
		{"to is a number", props{"to": 7}, "must be a list of strings"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			args := basic()
			for k, v := range c.over {
				args[k] = v
			}
			_, err := run(t, call(t, d, "send", args))
			wantErr(t, err, c.want)
		})
	}

	_, err := run(t, call(t, decl(t, nil, props{"host": "host.invalid", "from": nil}), "send", basic()))
	wantErr(t, err, "no sender")
	_, err = run(t, call(t, d, "receive", nil))
	wantErr(t, err, "unknown operation")
}

// parsed is a built message read back the way a mail reader would.
type parsed struct {
	header mail.Header
	parts  map[string]string // content type (no parameters) -> decoded body
	files  map[string]string // attachment name -> content
}

func parse(t *testing.T, data string) parsed {
	t.Helper()
	for _, line := range strings.Split(data, "\r\n") {
		if len(line) > 998 {
			t.Fatalf("a line of %d characters", len(line))
		}
		if strings.ContainsAny(line, "\r\n") {
			t.Fatalf("a bare CR or LF in %q", line)
		}
	}
	for i := 0; i < len(data); i++ {
		if data[i] > 126 {
			t.Fatalf("the message is not 7-bit at byte %d", i)
		}
	}
	m, err := mail.ReadMessage(strings.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	p := parsed{header: m.Header, parts: map[string]string{}, files: map[string]string{}}
	var walk func(ct, cte, disp string, body io.Reader)
	walk = func(ct, cte, disp string, body io.Reader) {
		media, params, err := mime.ParseMediaType(ct)
		if err != nil {
			t.Fatalf("Content-Type %q: %v", ct, err)
		}
		if strings.HasPrefix(media, "multipart/") {
			mr := multipart.NewReader(body, params["boundary"])
			for {
				part, err := mr.NextRawPart()
				if err == io.EOF {
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				walk(part.Header.Get("Content-Type"), part.Header.Get("Content-Transfer-Encoding"),
					part.Header.Get("Content-Disposition"), part)
			}
		}
		raw, _ := io.ReadAll(body)
		var text string
		switch cte {
		case "quoted-printable":
			dec, err := io.ReadAll(quotedprintable.NewReader(bytes.NewReader(raw)))
			if err != nil {
				t.Fatal(err)
			}
			text = string(dec)
		case "base64":
			dec, err := io.ReadAll(base64.NewDecoder(base64.StdEncoding, bytes.NewReader(raw)))
			if err != nil {
				t.Fatal(err)
			}
			text = string(dec)
		default:
			t.Fatalf("part %s has transfer encoding %q", media, cte)
		}
		if disp != "" {
			_, dp, err := mime.ParseMediaType(disp)
			if err != nil {
				t.Fatal(err)
			}
			p.files[dp["filename"]] = text
			return
		}
		p.parts[media] = text
	}
	walk(m.Header.Get("Content-Type"), m.Header.Get("Content-Transfer-Encoding"), "", m.Body)
	return p
}

func TestSendThroughSTARTTLSWithALogin(t *testing.T) {
	s := &fakeServer{mechs: "PLAIN LOGIN", user: "bot", pass: "s3cret-pass"}
	s.start(t)
	dir := t.TempDir()
	report := filepath.Join(dir, "relatório.csv")
	if err := os.WriteFile(report, []byte("a,b\n1,2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	blob := bytes.Repeat([]byte{0, 1, 2, 250, 251}, 200)
	if err := os.WriteFile(filepath.Join(dir, "data.bin"), blob, 0o600); err != nil {
		t.Fatal(err)
	}

	long := strings.Repeat("Uma linha bem comprida, com acentuação. ", 12)
	body := "Olá,\n\n" + long + "\n.\n.um ponto no início\nfim"
	res, err := run(t, call(t, decl(t, s, props{"username": "bot", "password": "s3cret-pass"}), "send", props{
		"to":          []string{"Ana Souza <ana@example.com>", "team@example.com"},
		"cc":          []string{"José <jose@example.com>"},
		"bcc":         []string{"audit@example.com", "TEAM@example.com"},
		"reply_to":    "noreply@example.com",
		"subject":     "Relatório diário — " + strings.Repeat("ação ", 30),
		"text":        body,
		"html":        "<p>Olá — <b>tudo verde</b></p>",
		"attachments": []string{report, filepath.Join(dir, "data.bin")},
		"message_id":  "run-42",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if res["message_id"] != "<run-42@example.com>" || res["response"] != "250 2.0.0 queued as FAKE1" {
		t.Errorf("result %v", res)
	}
	wantTo := []string{"ana@example.com", "team@example.com", "jose@example.com", "audit@example.com"}
	if got := strings.Join(res["recipients"].([]string), " "); got != strings.Join(wantTo, " ") {
		t.Errorf("recipients %q", got)
	}

	sent := s.sent()
	if len(sent) != 1 {
		t.Fatalf("%d messages sent", len(sent))
	}
	m := sent[0]
	if !m.TLS || m.From != "builds@example.com" || strings.Join(m.To, " ") != strings.Join(wantTo, " ") {
		t.Errorf("envelope: tls %v, from %s, to %v", m.TLS, m.From, m.To)
	}
	if len(s.logins) != 1 || s.logins[0] != "PLAIN bot s3cret-pass" {
		t.Errorf("logins %v", s.logins)
	}
	p := parse(t, m.Data)
	// Not "bcc" anywhere in the text: a random MIME boundary, in hex, may hold it.
	if _, ok := p.header["Bcc"]; ok || strings.Contains(strings.ToLower(m.Data), "audit@") {
		t.Error("the message names its bcc recipient")
	}
	dec := new(mime.WordDecoder)
	subject, _ := dec.DecodeHeader(p.header.Get("Subject"))
	if !strings.HasPrefix(subject, "Relatório diário — ação ação") || !strings.HasSuffix(subject, "ação ") {
		t.Errorf("subject %q", subject)
	}
	to, err := p.header.AddressList("To")
	if err != nil || len(to) != 2 || to[0].Name != "Ana Souza" || to[1].Address != "team@example.com" {
		t.Errorf("To %v, err %v", to, err)
	}
	cc, _ := p.header.AddressList("Cc")
	if len(cc) != 1 || cc[0].Name != "José" {
		t.Errorf("Cc %v", cc)
	}
	if p.header.Get("Reply-To") != "<noreply@example.com>" || p.header.Get("Message-Id") != "<run-42@example.com>" ||
		p.header.Get("Mime-Version") != "1.0" {
		t.Errorf("headers %v", p.header)
	}
	if _, err := p.header.Date(); err != nil {
		t.Errorf("Date: %v", err)
	}
	if got := p.parts["text/plain"]; got != strings.ReplaceAll(body, "\n", "\r\n")+"\r\n" {
		t.Errorf("text body %q", got)
	}
	if got := p.parts["text/html"]; got != "<p>Olá — <b>tudo verde</b></p>\r\n" {
		t.Errorf("html body %q", got)
	}
	if p.files["relatório.csv"] != "a,b\n1,2\n" || p.files["data.bin"] != string(blob) {
		t.Errorf("attachments %v", len(p.files))
	}
}

func TestSendVariants(t *testing.T) {
	t.Run("LOGIN when the server has no PLAIN", func(t *testing.T) {
		s := &fakeServer{mechs: "LOGIN", user: "bot", pass: "pw-123456"}
		s.start(t)
		if _, err := run(t, call(t, decl(t, s, props{"username": "bot", "password": "pw-123456"}), "send", basic())); err != nil {
			t.Fatal(err)
		}
		if len(s.logins) != 1 || s.logins[0] != "LOGIN bot pw-123456" {
			t.Errorf("logins %v", s.logins)
		}
	})
	t.Run("a wrong password", func(t *testing.T) {
		s := &fakeServer{mechs: "PLAIN", user: "bot", pass: "right"}
		s.start(t)
		_, err := run(t, call(t, decl(t, s, props{"username": "bot", "password": "wrong-password"}), "send", basic()))
		wantErr(t, err, "535")
		if strings.Contains(err.Error(), "wrong-password") {
			t.Errorf("the error carries the password: %v", err)
		}
		if s.saw("MAIL") {
			t.Error("MAIL after a failed login")
		}
	})
	t.Run("no mechanism in common", func(t *testing.T) {
		s := &fakeServer{mechs: "CRAM-MD5 XOAUTH2"}
		s.start(t)
		_, err := run(t, call(t, decl(t, s, props{"username": "bot", "password": "pw"}), "send", basic()))
		wantErr(t, err, "it offers: CRAM-MD5 XOAUTH2")
	})
	t.Run("no STARTTLS is not a reason to send in the clear", func(t *testing.T) {
		s := &fakeServer{noStartTLS: true}
		s.start(t)
		_, err := run(t, call(t, decl(t, s, nil), "send", basic()))
		wantErr(t, err, "does not fall back")
		if s.saw("MAIL") || len(s.sent()) != 0 {
			t.Error("something was sent")
		}
	})
	t.Run("a certificate for another name", func(t *testing.T) {
		s := &fakeServer{}
		s.start(t)
		rootCAs = nil // the system's: the fake's certificate is unknown to them
		_, err := run(t, call(t, decl(t, s, nil), "send", basic()))
		wantErr(t, err, "certificate")
		if s.saw("MAIL") {
			t.Error("MAIL after a failed handshake")
		}
	})
	t.Run("implicit TLS", func(t *testing.T) {
		s := &fakeServer{implicit: true}
		s.start(t)
		if _, err := run(t, call(t, decl(t, s, props{"tls": "implicit"}), "send", basic())); err != nil {
			t.Fatal(err)
		}
		if sent := s.sent(); len(sent) != 1 || !sent[0].TLS {
			t.Errorf("sent %v", sent)
		}
	})
	t.Run("tls none, text only, per-call sender", func(t *testing.T) {
		s := &fakeServer{}
		s.start(t)
		args := basic()
		args["from"] = "Other <other@example.com>"
		res, err := run(t, call(t, decl(t, s, props{"tls": "none", "from": nil}), "send", args))
		if err != nil {
			t.Fatal(err)
		}
		sent := s.sent()
		if len(sent) != 1 || sent[0].TLS || sent[0].From != "other@example.com" || s.saw("STARTTLS") {
			t.Fatalf("sent %v", sent)
		}
		p := parse(t, sent[0].Data)
		if p.parts["text/plain"] != "All green.\r\n" || len(p.parts) != 1 {
			t.Errorf("parts %v", p.parts)
		}
		id := res["message_id"].(string)
		if !strings.HasSuffix(id, "@example.com>") || len(id) != len("<@example.com>")+32 || p.header.Get("Message-Id") != id {
			t.Errorf("message id %q", id)
		}
	})
	t.Run("a refused recipient sends nothing", func(t *testing.T) {
		s := &fakeServer{}
		s.start(t)
		args := basic()
		args["cc"] = []string{"nobody@example.com"}
		_, err := run(t, call(t, decl(t, s, nil), "send", args))
		wantErr(t, err, "recipient nobody@example.com refused; nothing was sent: 550")
		if s.saw("DATA") || len(s.sent()) != 0 {
			t.Error("the message was sent")
		}
	})
	t.Run("larger than the server takes", func(t *testing.T) {
		s := &fakeServer{size: 300}
		s.start(t)
		args := basic()
		args["text"] = strings.Repeat("x", 400)
		_, err := run(t, call(t, decl(t, s, nil), "send", args))
		wantErr(t, err, "the server takes at most 300")
		if s.saw("MAIL") {
			t.Error("MAIL for a message too large")
		}
	})
	t.Run("timeout", func(t *testing.T) {
		s := &fakeServer{stall: true}
		s.start(t)
		start := time.Now()
		_, err := run(t, call(t, decl(t, s, props{"timeout": "300ms"}), "send", basic()))
		wantErr(t, err, "timed out (the limit is 300ms")
		if time.Since(start) > 5*time.Second {
			t.Errorf("took %s", time.Since(start))
		}
	})
}

func TestVerify(t *testing.T) {
	s := &fakeServer{mechs: "PLAIN", user: "bot", pass: "pw-123456", size: 1000}
	s.start(t)
	res, err := run(t, call(t, decl(t, s, props{"username": "bot", "password": "pw-123456"}), "verify", nil))
	if err != nil {
		t.Fatal(err)
	}
	if res["ok"] != true || res["tls"] != "TLS 1.3" || res["auth"] != "PLAIN" || res["max_size"] != int64(1000) ||
		res["host"] != s.host || res["port"] != s.port {
		t.Errorf("result %v", res)
	}
	if s.saw("MAIL") || len(s.sent()) != 0 {
		t.Error("verify sent something")
	}

	plain := &fakeServer{}
	plain.start(t)
	res, err = run(t, call(t, decl(t, plain, props{"tls": "none"}), "verify", nil))
	if err != nil || res["tls"] != "none" || res["auth"] != "none" || res["max_size"] != nil {
		t.Errorf("result %v, err %v", res, err)
	}
}

// TestServe drives the process's loop as the host does.
func TestServe(t *testing.T) {
	s := &fakeServer{stall: true}
	s.start(t)
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	done := make(chan struct{})
	go func() { serve(inR, outW); close(done) }()
	out := bufio.NewReader(outR)
	send := func(v any) {
		line, _ := json.Marshal(v)
		_, _ = inW.Write(append(line, '\n'))
	}
	recv := func() map[string]any {
		line, err := out.ReadBytes('\n')
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(line, &m); err != nil {
			t.Fatal(err)
		}
		return m
	}

	send(map[string]any{"id": 1, "method": "initialize", "params": map[string]any{"api_version": "1"}})
	hello := recv()["result"].(map[string]any)
	if hello["extension"].(map[string]any)["version"] != extVersion || hello["capabilities"].([]any)[0] != "cancel" {
		t.Errorf("initialize: %v", hello)
	}

	send(map[string]any{"id": 2, "method": "call", "params": call(t, decl(t, s, nil), "verify", nil)})
	if m := recv(); m["id"] != float64(2) || m["result"].(map[string]any)["ok"] != true {
		t.Errorf("verify: %v", m)
	}

	// A send the server never answers, cancelled by the host.
	send(map[string]any{"id": 3, "method": "call", "params": call(t, decl(t, s, nil), "send", basic())})
	for !s.saw("DATA") {
		time.Sleep(5 * time.Millisecond)
	}
	send(map[string]any{"method": "$/cancel", "params": map[string]any{"id": 3}})
	if m := recv(); m["id"] != float64(3) || !strings.Contains(m["error"].(map[string]any)["message"].(string), "cancelled") {
		t.Errorf("cancelled send: %v", m)
	}

	send(map[string]any{"id": 4, "method": "nope"})
	if m := recv(); m["error"] == nil {
		t.Errorf("unknown method: %v", m)
	}
	send(map[string]any{"method": "shutdown"})
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("serve did not return after shutdown")
	}
}
