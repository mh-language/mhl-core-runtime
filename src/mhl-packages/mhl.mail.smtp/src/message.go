package main

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"net/textproto"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// maxMessage is the largest message, attachments encoded, a send carries.
const maxMessage = 25 << 20

// message is one send's arguments, checked.
type message struct {
	From        *mail.Address
	To, Cc, Bcc []*mail.Address
	ReplyTo     *mail.Address
	Subject     string
	Text, HTML  string
	Attachments []attachment
	MessageID   string // with its angle brackets
	Date        time.Time
}

type attachment struct {
	Name        string
	ContentType string
	Data        []byte
}

// sendArgs is every argument send takes.
var sendArgs = map[string]bool{
	"to": true, "subject": true, "text": true, "html": true, "cc": true, "bcc": true,
	"reply_to": true, "from": true, "attachments": true, "message_id": true,
}

// readMessage reads send's arguments and applies the declaration's rules:
// the default sender and the recipients it allows.
func readMessage(cfg config, p callParams) (message, error) {
	m := message{From: cfg.From, Date: time.Now()}
	for name := range p.NamedArgs {
		if !sendArgs[name] {
			return message{}, fmt.Errorf("send: unknown argument %q", name)
		}
	}
	if len(p.Args) > len(sendArgs) {
		return message{}, fmt.Errorf("send: too many arguments")
	}
	var err error
	if m.To, err = addressList(p, "to", 0); err != nil {
		return message{}, err
	}
	if m.Subject, err = stringArg(p, "subject", 1); err != nil {
		return message{}, err
	}
	if m.Text, err = stringArg(p, "text", 2); err != nil {
		return message{}, err
	}
	if m.HTML, err = stringArg(p, "html", 3); err != nil {
		return message{}, err
	}
	if m.Cc, err = addressList(p, "cc", 4); err != nil {
		return message{}, err
	}
	if m.Bcc, err = addressList(p, "bcc", 5); err != nil {
		return message{}, err
	}
	replyTo, err := stringArg(p, "reply_to", 6)
	if err != nil {
		return message{}, err
	}
	if strings.TrimSpace(replyTo) != "" {
		if m.ReplyTo, err = parseAddress("send: reply_to", replyTo); err != nil {
			return message{}, err
		}
	}
	from, err := stringArg(p, "from", 7)
	if err != nil {
		return message{}, err
	}
	if strings.TrimSpace(from) != "" {
		if m.From, err = parseAddress("send: from", from); err != nil {
			return message{}, err
		}
	}
	paths, err := stringList(p, "attachments", 8)
	if err != nil {
		return message{}, err
	}
	messageID, err := stringArg(p, "message_id", 9)
	if err != nil {
		return message{}, err
	}

	switch {
	case m.From == nil:
		return message{}, fmt.Errorf("send: no sender: give from: here, or in the declaration %s", cfg.Name)
	case len(m.To)+len(m.Cc)+len(m.Bcc) == 0:
		return message{}, fmt.Errorf("send: no recipient: to, cc and bcc are all empty")
	case m.Text == "" && m.HTML == "":
		return message{}, fmt.Errorf("send: no body: give text, html or both")
	case strings.ContainsAny(m.Subject, "\r\n"):
		return message{}, fmt.Errorf("send: subject is one line: it has a line break")
	case strings.IndexFunc(m.Subject, isControl) >= 0:
		return message{}, fmt.Errorf("send: subject has a control character")
	}
	for _, a := range m.recipients() {
		if !cfg.allows(a) {
			return message{}, fmt.Errorf("send: %s is not a recipient %s allows (allowed_recipients: %s); nothing was sent",
				a, cfg.Name, strings.Join(cfg.Allowed, ", "))
		}
	}

	domain := m.From.Address[strings.LastIndexByte(m.From.Address, '@')+1:]
	if m.MessageID, err = messageIDOf(messageID, domain); err != nil {
		return message{}, err
	}
	if m.Attachments, err = readAttachments(paths); err != nil {
		return message{}, err
	}
	return m, nil
}

func isControl(r rune) bool { return r < 0x20 || r == 0x7f }

// recipients is the envelope: every address of to, cc and bcc, once, in
// that order.
func (m message) recipients() []string {
	seen := map[string]bool{}
	out := []string{}
	for _, list := range [][]*mail.Address{m.To, m.Cc, m.Bcc} {
		for _, a := range list {
			if key := strings.ToLower(a.Address); !seen[key] {
				seen[key] = true
				out = append(out, a.Address)
			}
		}
	}
	return out
}

var (
	idLeft  = regexp.MustCompile("^[A-Za-z0-9!#$%&'*+/=?^_`{|}~-]+(\\.[A-Za-z0-9!#$%&'*+/=?^_`{|}~-]+)*$")
	idRight = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?$`)
)

// messageIDOf is the Message-ID header: the caller's id ("run-42",
// "run-42@host" or either in angle brackets), else a random one, at domain.
func messageIDOf(id, domain string) (string, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		b := make([]byte, 16)
		if _, err := rand.Read(b); err != nil {
			return "", fmt.Errorf("send: generating a Message-ID: %w", err)
		}
		return "<" + hex.EncodeToString(b) + "@" + domain + ">", nil
	}
	left, right := strings.TrimSuffix(strings.TrimPrefix(id, "<"), ">"), domain
	if at := strings.LastIndexByte(left, '@'); at >= 0 {
		left, right = left[:at], left[at+1:]
	}
	if !idLeft.MatchString(left) || !idRight.MatchString(right) || len(left)+len(right) > 200 {
		return "", fmt.Errorf(`send: message_id %q is not an id: letters, digits and punctuation without spaces, optionally "@host"`, id)
	}
	return "<" + left + "@" + right + ">", nil
}

func readAttachments(paths []string) ([]attachment, error) {
	var out []attachment
	var total int64
	for _, path := range paths {
		if strings.TrimSpace(path) == "" {
			return nil, fmt.Errorf("send: attachments has an empty path")
		}
		info, err := os.Stat(path)
		if err != nil {
			return nil, fmt.Errorf("send: attachment %s: %w", path, unwrapPath(err))
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("send: attachment %s is not a file", path)
		}
		// Base64 grows a file by a third.
		if total += info.Size() / 3 * 4; total > maxMessage {
			return nil, fmt.Errorf("send: the attachments are larger than a message carries (%d MiB, encoded)", maxMessage>>20)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("send: attachment %s: %w", path, unwrapPath(err))
		}
		name := filepath.Base(path)
		if strings.IndexFunc(name, isControl) >= 0 {
			return nil, fmt.Errorf("send: attachment %q: the file name has a control character", name)
		}
		ct := mime.TypeByExtension(strings.ToLower(filepath.Ext(name)))
		if ct == "" {
			ct = "application/octet-stream"
		}
		out = append(out, attachment{Name: name, ContentType: ct, Data: data})
	}
	return out, nil
}

// unwrapPath drops the path an *os.PathError repeats.
func unwrapPath(err error) error {
	if pe, ok := err.(*os.PathError); ok {
		return pe.Err
	}
	return err
}

// entity is one MIME part: its Content-* headers and its encoded body.
type entity struct {
	header textproto.MIMEHeader
	body   []byte
}

// build is the message as it goes after DATA: headers, a blank line, and the
// body, every line ending in CRLF and none longer than SMTP allows. Bcc
// recipients are in the envelope only.
func (m message) build() ([]byte, error) {
	var body entity
	switch {
	case m.Text != "" && m.HTML != "":
		var err error
		if body, err = multipartOf("alternative", textPart("plain", m.Text), textPart("html", m.HTML)); err != nil {
			return nil, err
		}
	case m.HTML != "":
		body = textPart("html", m.HTML)
	default:
		body = textPart("plain", m.Text)
	}
	if len(m.Attachments) > 0 {
		parts := []entity{body}
		for _, a := range m.Attachments {
			parts = append(parts, filePart(a))
		}
		var err error
		if body, err = multipartOf("mixed", parts...); err != nil {
			return nil, err
		}
	}

	var b bytes.Buffer
	writeHeader(&b, "From", m.From.String())
	if len(m.To) > 0 {
		writeHeader(&b, "To", joinAddresses(m.To))
	}
	if len(m.Cc) > 0 {
		writeHeader(&b, "Cc", joinAddresses(m.Cc))
	}
	if m.ReplyTo != nil {
		writeHeader(&b, "Reply-To", m.ReplyTo.String())
	}
	writeHeader(&b, "Subject", mime.QEncoding.Encode("utf-8", m.Subject))
	writeHeader(&b, "Date", m.Date.Format(time.RFC1123Z))
	writeHeader(&b, "Message-ID", m.MessageID)
	writeHeader(&b, "MIME-Version", "1.0")
	for _, k := range []string{"Content-Type", "Content-Transfer-Encoding"} {
		if v := body.header.Get(k); v != "" {
			writeHeader(&b, k, v)
		}
	}
	b.WriteString("\r\n")
	b.Write(body.body)
	if b.Len() > maxMessage {
		return nil, fmt.Errorf("send: the message is %d MiB encoded; one carries at most %d", b.Len()>>20, maxMessage>>20)
	}
	return b.Bytes(), nil
}

func joinAddresses(list []*mail.Address) string {
	parts := make([]string, len(list))
	for i, a := range list {
		parts[i] = a.String()
	}
	return strings.Join(parts, ", ")
}

// writeHeader writes "Name: value", folded at spaces so a line stays within
// 78 characters where the value has a space to break at.
func writeHeader(b *bytes.Buffer, name, value string) {
	line := name + ":"
	for _, word := range strings.Split(value, " ") {
		if len(line)+1+len(word) > 78 && len(line) > len(name)+1 {
			b.WriteString(line + "\r\n")
			line = ""
		}
		line += " " + word
	}
	b.WriteString(line + "\r\n")
}

// textPart is a text/<subtype> part in UTF-8, quoted-printable: 7-bit, lines
// within 76 characters, line breaks normalized to CRLF.
func textPart(subtype, s string) entity {
	var b bytes.Buffer
	w := quotedprintable.NewWriter(&b)
	_, _ = io.WriteString(w, s)
	_ = w.Close()
	if n := b.Len(); n == 0 || b.Bytes()[n-1] != '\n' {
		b.WriteString("\r\n")
	}
	return entity{
		header: textproto.MIMEHeader{
			"Content-Type":              {"text/" + subtype + "; charset=utf-8"},
			"Content-Transfer-Encoding": {"quoted-printable"},
		},
		body: b.Bytes(),
	}
}

func filePart(a attachment) entity {
	ct := mime.FormatMediaType(a.ContentType, map[string]string{"name": a.Name})
	if ct == "" {
		ct = "application/octet-stream"
	}
	enc := base64.StdEncoding.EncodeToString(a.Data)
	var b bytes.Buffer
	b.Grow(len(enc) + len(enc)/76*2 + 2)
	for len(enc) > 76 {
		b.WriteString(enc[:76] + "\r\n")
		enc = enc[76:]
	}
	b.WriteString(enc + "\r\n")
	return entity{
		header: textproto.MIMEHeader{
			"Content-Type":              {ct},
			"Content-Transfer-Encoding": {"base64"},
			"Content-Disposition":       {mime.FormatMediaType("attachment", map[string]string{"filename": a.Name})},
		},
		body: b.Bytes(),
	}
}

func multipartOf(subtype string, parts ...entity) (entity, error) {
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	for _, p := range parts {
		pw, err := w.CreatePart(p.header)
		if err != nil {
			return entity{}, fmt.Errorf("send: building the message: %w", err)
		}
		_, _ = pw.Write(p.body)
	}
	if err := w.Close(); err != nil {
		return entity{}, fmt.Errorf("send: building the message: %w", err)
	}
	return entity{
		header: textproto.MIMEHeader{"Content-Type": {"multipart/" + subtype + "; boundary=" + w.Boundary()}},
		body:   b.Bytes(),
	}, nil
}

func stringArg(p callParams, name string, pos int) (string, error) {
	raw, ok := p.arg(name, pos)
	if !ok {
		return "", nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", fmt.Errorf("send: %s must be a string", name)
	}
	return s, nil
}

// stringList reads a list of strings; one string is a list of one.
func stringList(p callParams, name string, pos int) ([]string, error) {
	raw, ok := p.arg(name, pos)
	if !ok {
		return nil, nil
	}
	var list []string
	if json.Unmarshal(raw, &list) == nil {
		return list, nil
	}
	var one string
	if json.Unmarshal(raw, &one) == nil {
		return []string{one}, nil
	}
	return nil, fmt.Errorf("send: %s must be a list of strings", name)
}

func addressList(p callParams, name string, pos int) ([]*mail.Address, error) {
	list, err := stringList(p, name, pos)
	if err != nil {
		return nil, err
	}
	out := make([]*mail.Address, 0, len(list))
	for _, s := range list {
		a, err := parseAddress("send: "+name, s)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, nil
}
