package main

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"math/big"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeServer is an SMTP server for one test: it records what clients send.
type fakeServer struct {
	// Behaviour, set before start.
	implicit   bool     // TLS from the first byte
	noStartTLS bool     // do not offer STARTTLS
	mechs      string   // AUTH mechanisms offered once the connection may carry a login; "" = none
	plainAuth  bool     // offer AUTH before TLS too
	size       int      // SIZE limit; 0 = not advertised
	stall      bool     // never answer DATA's body
	user, pass string   // the only login accepted
	lines      []string // every command line received, AUTH payloads decoded

	mu       sync.Mutex
	messages []fakeMessage
	logins   []string // "MECH user password"

	ln   net.Listener
	cert tls.Certificate
	host string
	port int
}

type fakeMessage struct {
	From string
	To   []string
	Data string
	TLS  bool
}

// start listens on a loopback port and trusts the server's certificate for
// the test.
func (s *fakeServer) start(t *testing.T) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "fake smtp"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage:    x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, DNSNames: []string{"localhost"},
		IsCA: true, BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ := x509.ParseCertificate(der)
	s.cert = tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	old := rootCAs
	rootCAs = pool
	t.Cleanup(func() { rootCAs = old })

	s.ln, err = net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.ln.Close() })
	s.host = "127.0.0.1"
	s.port = s.ln.Addr().(*net.TCPAddr).Port
	go func() {
		for {
			conn, err := s.ln.Accept()
			if err != nil {
				return
			}
			go s.session(conn)
		}
	}()
}

func (s *fakeServer) tlsConfig() *tls.Config {
	return &tls.Config{Certificates: []tls.Certificate{s.cert}}
}

func (s *fakeServer) record(line string) {
	s.mu.Lock()
	s.lines = append(s.lines, line)
	s.mu.Unlock()
}

func (s *fakeServer) session(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	secure := false
	if s.implicit {
		conn = tls.Server(conn, s.tlsConfig())
		secure = true
	}
	r := bufio.NewReader(conn)
	say := func(line string) { _, _ = conn.Write([]byte(line + "\r\n")) }
	read := func() (string, bool) {
		line, err := r.ReadString('\n')
		return strings.TrimRight(line, "\r\n"), err == nil
	}
	b64 := func(text string) string { return base64.StdEncoding.EncodeToString([]byte(text)) }
	unb64 := func(text string) string {
		raw, _ := base64.StdEncoding.DecodeString(text)
		return string(raw)
	}
	login := func(mech, user, pass string) {
		s.mu.Lock()
		s.logins = append(s.logins, mech+" "+user+" "+pass)
		s.mu.Unlock()
		if user == s.user && pass == s.pass {
			say("235 2.7.0 ok")
		} else {
			say("535 5.7.8 bad credentials")
		}
	}

	say("220 fake ESMTP")
	var msg fakeMessage
	for {
		line, ok := read()
		if !ok {
			return
		}
		verb := strings.ToUpper(strings.SplitN(line, " ", 2)[0])
		if verb != "AUTH" {
			s.record(line)
		}
		switch verb {
		case "EHLO":
			ext := []string{"fake", "8BITMIME"}
			if !secure && !s.noStartTLS && !s.implicit {
				ext = append(ext, "STARTTLS")
			}
			if s.mechs != "" && (secure || s.plainAuth) {
				ext = append(ext, "AUTH "+s.mechs)
			}
			if s.size > 0 {
				ext = append(ext, "SIZE "+strconv.Itoa(s.size))
			}
			for i, e := range ext {
				sep := "-"
				if i == len(ext)-1 {
					sep = " "
				}
				say("250" + sep + e)
			}
		case "STARTTLS":
			say("220 go ahead")
			conn = tls.Server(conn, s.tlsConfig())
			r = bufio.NewReader(conn)
			secure = true
		case "AUTH":
			parts := strings.Fields(line)
			s.record("AUTH " + parts[1])
			switch strings.ToUpper(parts[1]) {
			case "PLAIN":
				f := strings.Split(unb64(parts[2]), "\x00")
				login("PLAIN", f[1], f[2])
			case "LOGIN":
				say("334 " + b64("Username:"))
				user, _ := read()
				say("334 " + b64("Password:"))
				pass, _ := read()
				login("LOGIN", unb64(user), unb64(pass))
			default:
				say("504 unknown mechanism")
			}
		case "MAIL":
			msg = fakeMessage{From: between(line), TLS: secure}
			say("250 ok")
		case "RCPT":
			to := between(line)
			if strings.HasPrefix(to, "nobody@") {
				say("550 5.1.1 no such user")
				break
			}
			msg.To = append(msg.To, to)
			say("250 ok")
		case "DATA":
			say("354 go ahead")
			var b strings.Builder
			for {
				l, ok := read()
				if !ok {
					return
				}
				if l == "." {
					break
				}
				b.WriteString(strings.TrimPrefix(l, ".") + "\r\n")
			}
			if s.stall {
				time.Sleep(time.Minute)
				return
			}
			msg.Data = b.String()
			s.mu.Lock()
			s.messages = append(s.messages, msg)
			s.mu.Unlock()
			say("250 2.0.0 queued as FAKE1")
		case "NOOP", "RSET":
			say("250 ok")
		case "QUIT":
			say("221 bye")
			return
		default:
			say("502 not implemented")
		}
	}
}

func between(line string) string {
	i, j := strings.IndexByte(line, '<'), strings.IndexByte(line, '>')
	if i < 0 || j < i {
		return ""
	}
	return line[i+1 : j]
}

func (s *fakeServer) sent() []fakeMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]fakeMessage(nil), s.messages...)
}

func (s *fakeServer) saw(verb string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, l := range s.lines {
		if strings.HasPrefix(strings.ToUpper(l), verb) {
			return true
		}
	}
	return false
}
