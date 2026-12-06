package a2aserver_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mh-language/mhl-core-runtime/internal/a2aserver"
)

// whoAmI copies context.principal into its result so a test can read what
// identity the run saw.
const whoAmI = `
type Pedido = { id: string }
type Resposta = { principal: string }

workflow WhoAmI(req: Pedido): Resposta {
    step S { log(context.principal) }
    output: { principal: context.principal }
}
`

func principalServer(t *testing.T, cfg a2aserver.Config) *httptest.Server {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "w.mh"), []byte(whoAmI), 0o644); err != nil {
		t.Fatal(err)
	}
	h, err := a2aserver.HandlerConfig(dir, "http://test/", cfg, io.Discard)
	if err != nil {
		t.Fatalf("HandlerConfig: %v", err)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return ts
}

// sendWhoAmI runs WhoAmI blocking with headers and returns the HTTP status
// and, for a completed task, the principal the run reported.
func sendWhoAmI(t *testing.T, url string, headers map[string]string) (int, string) {
	t.Helper()
	body := `{"jsonrpc":"2.0","id":"1","method":"message/send","params":{"configuration":{"blocking":true},` +
		`"message":{"role":"user","messageId":"m1","parts":[{"kind":"text","text":"x"}],` +
		`"metadata":{"skill":"WhoAmI","input":{"id":"n1"}}}}}`
	req, _ := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode, ""
	}
	var out struct {
		Result struct {
			Status struct {
				State string `json:"state"`
			} `json:"status"`
			Artifacts []struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"artifacts"`
		} `json:"result"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out.Result.Status.State != "completed" || len(out.Result.Artifacts) == 0 {
		t.Fatalf("task did not complete: %+v", out.Result)
	}
	var vars struct {
		Principal *string `json:"principal"`
	}
	if err := json.Unmarshal([]byte(out.Result.Artifacts[0].Parts[0].Text), &vars); err != nil {
		t.Fatalf("artifact text: %v", err)
	}
	if vars.Principal == nil {
		t.Fatalf("artifact has no principal: %s", out.Result.Artifacts[0].Parts[0].Text)
	}
	return resp.StatusCode, *vars.Principal
}

// The trusted principal header of an authenticated call reaches the run as
// context.principal, one value per call.
func TestA2APrincipalReachesWorkflow(t *testing.T) {
	ts := principalServer(t, a2aserver.Config{Token: "t", PrincipalHeader: "X-Remetente"})

	for _, who := range []string{"drogon", "gendry"} {
		code, got := sendWhoAmI(t, ts.URL+"/", map[string]string{
			"Authorization": "Bearer t", "X-Remetente": who,
		})
		if code != http.StatusOK || got != who {
			t.Errorf("X-Remetente %q: status %d, context.principal = %q", who, code, got)
		}
	}

	// No header on the call: empty principal, the run still completes.
	if code, got := sendWhoAmI(t, ts.URL+"/", map[string]string{"Authorization": "Bearer t"}); code != http.StatusOK || got != "" {
		t.Errorf("no principal header: status %d, context.principal = %q, want \"\"", code, got)
	}

	// The header never stands in for the token.
	for _, h := range []map[string]string{
		{"X-Remetente": "drogon"},
		{"Authorization": "Bearer wrong", "X-Remetente": "drogon"},
	} {
		if code, _ := sendWhoAmI(t, ts.URL+"/", h); code != http.StatusUnauthorized {
			t.Errorf("headers %v: status %d, want 401", h, code)
		}
	}
}

// Without a configured principal header the header a caller sends is ignored.
func TestA2APrincipalHeaderIgnoredWhenNotConfigured(t *testing.T) {
	ts := principalServer(t, a2aserver.Config{Token: "t"})
	code, got := sendWhoAmI(t, ts.URL+"/", map[string]string{
		"Authorization": "Bearer t", "X-Remetente": "drogon",
	})
	if code != http.StatusOK || got != "" {
		t.Fatalf("status %d, context.principal = %q, want \"\"", code, got)
	}
}
