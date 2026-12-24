package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
)

// A server may send notifications (logging, progress), and under the handshake
// revisions requests of its own, before the response to a request, on the same
// stream. This file picks the response out of them.

// responseTo reports whether msg, one JSON-RPC message, answers request id. A
// message with a method is a notification or a request of the server's,
// whatever its id. An error whose id is null or absent is taken as the answer:
// that is how a server rejects a request it could not read (JSON-RPC 2.0 §5),
// and each stream here carries one request at a time.
func responseTo(msg []byte, id int) bool {
	var env struct {
		ID     json.RawMessage `json:"id"`
		Method json.RawMessage `json:"method"`
		Error  *RPCError       `json:"error"`
	}
	if json.Unmarshal(msg, &env) != nil || env.Method != nil {
		return false
	}
	if len(env.ID) == 0 || string(env.ID) == "null" {
		return env.Error != nil
	}
	return string(env.ID) == fmt.Sprint(id)
}

func noResponse(id int) error {
	return fmt.Errorf("no JSON-RPC response to request %d found", id)
}

// readJSONLine reads newline-delimited lines from r until one is the response
// to request id. Anything else is skipped: a server's log lines on stdout, its
// notifications, answers to other requests.
func readJSONLine(r *bufio.Reader, id int) ([]byte, error) {
	for {
		line, err := r.ReadBytes('\n')
		if msg := bytes.TrimSpace(line); responseTo(msg, id) {
			return msg, nil
		}
		if err == io.EOF {
			return nil, noResponse(id)
		}
		if err != nil {
			return nil, err
		}
	}
}

// readHTTPMessage reads the response to request id from an HTTP body: one JSON
// message, or an SSE stream with one message per event. A stream is read only
// up to the response, since a server may keep it open after that.
func readHTTPMessage(body io.Reader, id int) ([]byte, error) {
	r := bufio.NewReader(body)
	first, err := firstNonSpace(r)
	if err == io.EOF {
		return nil, noResponse(id)
	}
	if err != nil {
		return nil, err
	}
	if first == '{' || first == '[' {
		b, err := io.ReadAll(r)
		if err != nil {
			return nil, err
		}
		b = bytes.TrimSpace(b)
		// Malformed JSON goes on to the decoder, whose error says what is wrong.
		if json.Valid(b) && !responseTo(b, id) {
			return nil, noResponse(id)
		}
		return b, nil
	}

	var data []byte      // the current event's data: lines, joined by newlines
	var malformed []byte // the first event whose data is not JSON
	for {
		line, err := r.ReadBytes('\n')
		if err != nil && err != io.EOF {
			return nil, err
		}
		line = bytes.TrimRight(line, "\r\n")
		if value, ok := bytes.CutPrefix(line, []byte("data:")); ok {
			if data != nil {
				data = append(data, '\n')
			}
			data = append(data, bytes.TrimPrefix(value, []byte(" "))...)
		}
		// A blank line ends an event; so does the end of the stream.
		if len(line) == 0 || err == io.EOF {
			msg := bytes.TrimSpace(data)
			switch {
			case responseTo(msg, id):
				return msg, nil
			case len(msg) > 0 && malformed == nil && !json.Valid(msg):
				malformed = msg
			}
			data = nil
		}
		if err == io.EOF {
			if malformed != nil {
				return malformed, nil // the decoder's error says what is wrong
			}
			return nil, noResponse(id)
		}
	}
}

func firstNonSpace(r *bufio.Reader) (byte, error) {
	for {
		b, err := r.ReadByte()
		if err != nil {
			return 0, err
		}
		if b != ' ' && b != '\t' && b != '\r' && b != '\n' {
			return b, r.UnreadByte()
		}
	}
}
