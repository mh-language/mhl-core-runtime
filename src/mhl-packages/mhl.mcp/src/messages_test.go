package main

import (
	"bufio"
	"io"
	"strings"
	"testing"
)

const (
	notifyMsg   = `{"jsonrpc":"2.0","method":"notifications/message","params":{"data":"working"}}`
	serverPing  = `{"jsonrpc":"2.0","id":2,"method":"ping"}` // a request of the server's, with our id
	otherAnswer = `{"jsonrpc":"2.0","id":99,"result":"other"}`
	answer      = `{"jsonrpc":"2.0","id":2,"result":"ours"}`
	nullIDError = `{"jsonrpc":"2.0","id":null,"error":{"code":-32600,"message":"Invalid Request"}}`
)

func TestResponseTo(t *testing.T) {
	for msg, want := range map[string]bool{
		answer:      true,
		nullIDError: true,
		`{"jsonrpc":"2.0","error":{"code":-32600,"message":"x"}}`: true,
		`{"jsonrpc":"2.0","id":2}`:                                true, // ours, and refused by the decoder
		`{"jsonrpc":"2.0","id":null,"result":1}`:                  false,
		`{"jsonrpc":"2.0","id":"2","result":1}`:                   false,
		notifyMsg:                                                 false,
		serverPing:                                                false,
		otherAnswer:                                               false,
		`{"level":"info","msg":"a JSON log line"}`:                false,
		"starting...":                                             false,
		"":                                                        false,
	} {
		if got := responseTo([]byte(msg), 2); got != want {
			t.Errorf("responseTo(%s) = %v, want %v", msg, got, want)
		}
	}
}

func TestReadJSONLineSkipsWhatIsNotTheResponse(t *testing.T) {
	in := strings.Join([]string{"booting", notifyMsg, serverPing, otherAnswer, answer, ""}, "\n")
	got, err := readJSONLine(bufio.NewReader(strings.NewReader(in)), 2)
	if err != nil || string(got) != answer {
		t.Fatalf("got %s, %v", got, err)
	}
	if _, err := readJSONLine(bufio.NewReader(strings.NewReader(notifyMsg+"\n")), 2); err == nil {
		t.Fatal("a stream with only a notification has no response")
	}
}

func TestReadHTTPMessage(t *testing.T) {
	event := func(s string) string { return "event: message\ndata: " + s + "\n\n" }
	for name, body := range map[string]string{
		"plain JSON":           "\n" + answer + "\n",
		"one event":            event(answer),
		"notification first":   event(notifyMsg) + event(serverPing) + event(otherAnswer) + event(answer),
		"comments, empty data": ": keep-alive\n\nid: 1\ndata:\n\n" + event(answer),
		"CRLF, no space":       "data:" + answer + "\r\n\r\n",
		"data over two lines":  "data: {\"jsonrpc\":\"2.0\",\"id\":2,\ndata: \"result\":\"ours\"}\n\n",
		"no final blank line":  "data: " + answer,
		"text, then JSON":      "data: hello\n\n" + event(answer),
	} {
		got, err := readHTTPMessage(strings.NewReader(body), 2)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if res, err := decodeResponse(ServerConfig{}, got); err != nil || string(res.Raw) != `"ours"` {
			t.Errorf("%s: result = %s, %v", name, res.Raw, err)
		}
	}
	for name, body := range map[string]string{
		"empty": "", "only a notification": event(notifyMsg), "another id": otherAnswer,
	} {
		if got, err := readHTTPMessage(strings.NewReader(body), 2); err == nil {
			t.Errorf("%s: got %s, want an error", name, got)
		}
	}
}

// A server may keep the stream open after the response.
func TestReadHTTPMessageDoesNotWaitForTheStreamToEnd(t *testing.T) {
	pr, pw := io.Pipe()
	defer pw.Close()
	go io.WriteString(pw, "data: "+answer+"\n\n")
	if got, err := readHTTPMessage(pr, 2); err != nil || string(got) != answer {
		t.Fatalf("got %s, %v", got, err)
	}
}

func TestResponseWithoutResultOrErrorIsAnError(t *testing.T) {
	if _, err := decodeResponse(ServerConfig{}, []byte(`{"jsonrpc":"2.0","id":2}`)); err == nil {
		t.Error("want an error, not an empty result")
	}
	if res, err := decodeResponse(ServerConfig{}, []byte(`{"jsonrpc":"2.0","id":2,"result":null}`)); err != nil || string(res.Raw) != "null" {
		t.Errorf("an explicit null is a result: %s, %v", res.Raw, err)
	}
}
