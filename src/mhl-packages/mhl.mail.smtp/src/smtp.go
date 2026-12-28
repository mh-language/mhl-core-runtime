package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/smtp"
	"os"
	"strconv"
	"strings"
)

// rootCAs replaces the system's certificate authorities; tests set it.
var rootCAs *x509.CertPool

// connInfo is what a connection ended up with.
type connInfo struct {
	TLS  string // the negotiated version, or "none"
	Auth string // the mechanism used, or "none"
	Size int64  // the server's SIZE limit; 0 when it gave none
}

func (i connInfo) maxSize() any {
	if i.Size <= 0 {
		return nil
	}
	return i.Size
}

// session is one authenticated connection, ready for a message.
type session struct {
	client *smtp.Client
	info   connInfo
	stop   func() bool
}

func (s *session) close() {
	s.stop()
	_ = s.client.Close()
}

// connect opens the connection the declaration describes: TCP, TLS as tls:
// says, EHLO, and the login when the declaration has one. ctx ending closes
// the connection, which fails whatever command is waiting on it.
func connect(ctx context.Context, cfg config) (*session, error) {
	addr := net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("%s: connecting to %s: %w", cfg.Name, addr, ctxErr(ctx, cfg, err))
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	fail := func(what string, err error) (*session, error) {
		stop()
		_ = conn.Close()
		return nil, fmt.Errorf("%s: %s %s: %w", cfg.Name, what, addr, ctxErr(ctx, cfg, err))
	}

	tlsConfig := &tls.Config{ServerName: cfg.Host, MinVersion: tls.VersionTLS12, RootCAs: rootCAs}
	if cfg.TLS == tlsImplicit {
		tc := tls.Client(conn, tlsConfig)
		if err := tc.HandshakeContext(ctx); err != nil {
			return fail("TLS with", err)
		}
		conn = tc
	}
	c, err := smtp.NewClient(conn, cfg.Host)
	if err != nil {
		return fail("greeting of", err)
	}
	helo := cfg.Helo
	if helo == "" {
		if helo, _ = os.Hostname(); !heloName.MatchString(helo) {
			helo = "localhost"
		}
	}
	if err := c.Hello(helo); err != nil {
		return fail("EHLO to", err)
	}
	if cfg.TLS == tlsStartTLS {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return fail("STARTTLS with", errors.New(`the server does not offer it, and this package does not fall back to an unencrypted connection (tls: "implicit" for port 465; tls: "none" to send in the clear)`))
		}
		if err := c.StartTLS(tlsConfig); err != nil {
			return fail("STARTTLS with", err)
		}
	}

	info := connInfo{TLS: "none", Auth: "none"}
	if state, ok := c.TLSConnectionState(); ok {
		info.TLS = tls.VersionName(state.Version)
	}
	if ok, param := c.Extension("SIZE"); ok {
		info.Size, _ = strconv.ParseInt(strings.TrimSpace(param), 10, 64)
	}
	if cfg.Username != "" {
		if !cfg.secure() {
			return fail("login to", errors.New(`the password would travel unencrypted: tls is "none" and the host is not this machine`))
		}
		_, mechs := c.Extension("AUTH")
		auth := pickAuth(mechs, cfg)
		if auth == nil {
			return fail("login to", fmt.Errorf("the server offers no login this package speaks (PLAIN, LOGIN); it offers: %s", orNone(mechs)))
		}
		if err := c.Auth(auth); err != nil {
			return fail("login to", err)
		}
		info.Auth = auth.name
	}
	return &session{client: c, info: info, stop: stop}, nil
}

func orNone(s string) string {
	if strings.TrimSpace(s) == "" {
		return "none"
	}
	return s
}

// ctxErr is the reason a step failed: the call's own end when that is what
// closed the connection, else err.
func ctxErr(ctx context.Context, cfg config, err error) error {
	// The connection carries the call's deadline, and may notice it first.
	var netErr net.Error
	switch {
	case ctx.Err() == context.Canceled:
		return errors.New("cancelled")
	case ctx.Err() == context.DeadlineExceeded, errors.As(err, &netErr) && netErr.Timeout():
		return fmt.Errorf("timed out (the limit is %s; the declaration's timeout: changes it)", cfg.Timeout)
	}
	return err
}

// verify connects and logs in as a send would, and sends nothing.
func verify(ctx context.Context, cfg config) (connInfo, error) {
	s, err := connect(ctx, cfg)
	if err != nil {
		return connInfo{}, err
	}
	defer s.close()
	if err := s.client.Noop(); err != nil {
		return connInfo{}, fmt.Errorf("%s: NOOP: %w", cfg.Name, ctxErr(ctx, cfg, err))
	}
	_ = s.client.Quit()
	return s.info, nil
}

// deliver sends data from from to every one of recipients, and returns the
// server's reply to the message. A recipient the server refuses ends the
// transaction before the message is sent.
func deliver(ctx context.Context, cfg config, from string, recipients []string, data []byte) (string, error) {
	s, err := connect(ctx, cfg)
	if err != nil {
		return "", err
	}
	defer s.close()
	c := s.client
	fail := func(what string, err error) (string, error) {
		return "", fmt.Errorf("%s: %s: %w", cfg.Name, what, ctxErr(ctx, cfg, err))
	}
	if s.info.Size > 0 && int64(len(data)) > s.info.Size {
		return fail("send", fmt.Errorf("the message is %d bytes and the server takes at most %d", len(data), s.info.Size))
	}
	if err := c.Mail(from); err != nil {
		return fail("sender "+from+" refused", err)
	}
	for _, r := range recipients {
		if err := c.Rcpt(r); err != nil {
			return fail("recipient "+r+" refused; nothing was sent", err)
		}
	}
	id, err := c.Text.Cmd("DATA")
	if err != nil {
		return fail("DATA", err)
	}
	c.Text.StartResponse(id)
	_, _, err = c.Text.ReadResponse(354)
	c.Text.EndResponse(id)
	if err != nil {
		return fail("DATA", err)
	}
	w := c.Text.DotWriter()
	if _, err := w.Write(data); err != nil {
		return fail("sending the message", err)
	}
	if err := w.Close(); err != nil {
		return fail("sending the message", err)
	}
	code, text, err := c.Text.ReadResponse(250)
	if err != nil {
		return fail("the server refused the message", err)
	}
	_ = c.Quit()
	return strconv.Itoa(code) + " " + strings.ReplaceAll(text, "\n", " "), nil
}

// auth is one SASL mechanism, PLAIN or LOGIN.
type auth struct {
	name           string
	user, password string
	step           int
}

// pickAuth chooses among the mechanisms the server advertised.
func pickAuth(advertised string, cfg config) *auth {
	has := map[string]bool{}
	for _, m := range strings.Fields(strings.ToUpper(advertised)) {
		has[m] = true
	}
	for _, name := range []string{"PLAIN", "LOGIN"} {
		if has[name] {
			return &auth{name: name, user: cfg.Username, password: cfg.Password}
		}
	}
	return nil
}

func (a *auth) Start(*smtp.ServerInfo) (string, []byte, error) {
	if a.name == "PLAIN" {
		return "PLAIN", []byte("\x00" + a.user + "\x00" + a.password), nil
	}
	return "LOGIN", nil, nil
}

func (a *auth) Next(_ []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	a.step++
	switch {
	case a.name == "LOGIN" && a.step == 1:
		return []byte(a.user), nil
	case a.name == "LOGIN" && a.step == 2:
		return []byte(a.password), nil
	}
	return nil, errors.New("the server asked for more than a user name and a password")
}
