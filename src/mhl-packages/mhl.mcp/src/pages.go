package main

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// A server may split its tools/list into pages: a page with more after it
// carries a nextCursor, which the next request sends back as its cursor (MCP
// §Pagination). A caller of this package always gets the whole catalogue.

// maxPages bounds one tools/list, against a server whose cursors never end.
const maxPages = 100

// sendFunc issues a request on whatever carries the first one: the same
// process, the same session, or another stateless request.
type sendFunc func(ToolRequest) (Result, error)

// nextCursor is a tools/list page's cursor exactly as the server wrote it, or
// nil on the last page. Clients must not interpret a cursor; null and "" are
// what servers that always write the field put on the last page.
func nextCursor(page Result) json.RawMessage {
	var p struct {
		NextCursor json.RawMessage `json:"nextCursor"`
	}
	if json.Unmarshal(page.Raw, &p) != nil {
		return nil
	}
	switch string(p.NextCursor) {
	case "", "null", `""`:
		return nil
	}
	return p.NextCursor
}

// eachPage calls visit with first and then every page after it, until visit
// returns false or the last page. A catalogue it cannot read to the end is an
// error, never a shorter catalogue.
func eachPage(server ServerConfig, first Result, send sendFunc, visit func(Result) (bool, error)) error {
	fail := func(n int, msg string, err error) error {
		return &MCPError{Server: server.Name, Transport: string(server.Transport), Message: fmt.Sprintf("tools/list page %d: %s", n, msg), Err: err}
	}
	page := first
	seen := map[string]bool{}
	for n := 1; ; n++ {
		more, err := visit(page)
		if err != nil {
			return fail(n, "malformed result", err)
		}
		cursor := nextCursor(page)
		if !more || cursor == nil {
			return nil
		}
		if seen[string(cursor)] {
			return fail(n, "the server repeated a nextCursor, so the list has no end", nil)
		}
		seen[string(cursor)] = true
		if n == maxPages {
			return fail(n, fmt.Sprintf("the server has more pages than the limit of %d", maxPages), nil)
		}
		// The code of a failure here stays under this error's own: a refused
		// cursor says nothing about the revision the server speaks.
		page, err = send(ToolRequest{Method: "tools/list", Params: map[string]any{"cursor": cursor}})
		if err != nil {
			return fail(n+1, "request failed", err)
		}
		if page.IsInputRequired() {
			return fail(n+1, "the server requires additional input", nil)
		}
	}
}

// wholeList is first, the answer to request, with the tools of the pages after
// it. Any other answer, and a list in one page, comes back as it is.
func wholeList(server ServerConfig, request ToolRequest, first Result, send sendFunc) (Result, error) {
	if request.Method != "tools/list" || nextCursor(first) == nil {
		return first, nil
	}
	tools := []json.RawMessage{}
	err := eachPage(server, first, send, func(page Result) (bool, error) {
		var p struct {
			Tools []json.RawMessage `json:"tools"`
		}
		if err := json.Unmarshal(page.Raw, &p); err != nil {
			return false, err
		}
		tools = append(tools, p.Tools...)
		return true, nil
	})
	if err != nil {
		return Result{}, err
	}

	var fields map[string]json.RawMessage
	if err := json.Unmarshal(first.Raw, &fields); err != nil {
		return Result{}, err
	}
	delete(fields, "nextCursor")
	if fields["tools"], err = json.Marshal(tools); err != nil {
		return Result{}, err
	}
	var raw bytes.Buffer
	enc := json.NewEncoder(&raw)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(fields); err != nil {
		return Result{}, err
	}
	first.Raw = bytes.TrimSpace(raw.Bytes())
	return first, nil
}
