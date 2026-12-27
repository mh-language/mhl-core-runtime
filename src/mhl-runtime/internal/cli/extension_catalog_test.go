package cli_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/mh-language/mhl-core-runtime/internal/cli"
	"github.com/mh-language/mhl-core-runtime/internal/extension/official"
)

type listedCatalog struct {
	Version   int `json:"version"`
	Installed []struct {
		ID           string `json:"id"`
		Origin       string `json:"origin"`
		OK           bool   `json:"ok"`
		Declarations []struct {
			Kind       string `json:"kind"`
			Properties []struct {
				Name string `json:"name"`
				Type string `json:"type"`
			} `json:"properties"`
		} `json:"declarations"`
	} `json:"installed"`
	Official []struct {
		ID        string   `json:"id"`
		Kinds     []string `json:"kinds"`
		Summary   string   `json:"summary"`
		Installed bool     `json:"installed"`
	} `json:"official"`
}

func listCatalog(t *testing.T) listedCatalog {
	t.Helper()
	var buf bytes.Buffer
	if err := cli.Run([]string{"extension", "list", "--format", "json"}, &buf); err != nil {
		t.Fatalf("extension list --format json: %v", err)
	}
	var c listedCatalog
	if err := json.Unmarshal(buf.Bytes(), &c); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, buf.String())
	}
	return c
}

// With nothing installed the JSON list is still whole: no extension, and
// every official package, described and not installed.
func TestExtensionListJSONOfAnEmptyProject(t *testing.T) {
	t.Setenv("MHL_BUNDLED_EXTENSIONS", "")
	t.Chdir(t.TempDir())
	c := listCatalog(t)
	if c.Version != 1 || c.Installed == nil || len(c.Installed) != 0 {
		t.Fatalf("version %d, installed %v; want version 1 and an empty list", c.Version, c.Installed)
	}
	if len(c.Official) != len(official.IDs()) {
		t.Fatalf("%d official packages, want %d", len(c.Official), len(official.IDs()))
	}
	for _, o := range c.Official {
		if o.Installed || len(o.Kinds) == 0 || o.Summary == "" {
			t.Errorf("official %+v: want its kinds and summary, not installed", o)
		}
	}
}

// An installed extension is listed with what its manifest declares.
func TestExtensionListJSONDescribesAnInstalledExtension(t *testing.T) {
	t.Setenv("MHL_BUNDLED_EXTENSIONS", "")
	body, sum := tgzExtension(t, "mhl-demo_linux_amd64")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(body) }))
	defer srv.Close()
	t.Chdir(t.TempDir())
	var out bytes.Buffer
	if err := cli.Run([]string{"extension", "install", srv.URL + "/mhl-demo_linux_amd64.tar.gz#sha256=" + sum}, &out); err != nil {
		t.Fatalf("install: %v\n%s", err, out.String())
	}
	c := listCatalog(t)
	if len(c.Installed) != 1 {
		t.Fatalf("installed = %+v, want one", c.Installed)
	}
	got := c.Installed[0]
	if got.ID == "" || got.Origin != "project" || !got.OK {
		t.Errorf("installed entry %+v: want an id, origin project, ok", got)
	}
	if len(got.Declarations) == 0 || got.Declarations[0].Kind == "" {
		t.Errorf("installed entry carries no declaration: %+v", got)
	}
}

func TestExtensionListRefusesAnUnknownFormat(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, args := range [][]string{{"extension", "list", "--format", "yaml"}, {"extension", "list", "extra"}} {
		if err := cli.Run(args, &bytes.Buffer{}); err == nil {
			t.Errorf("%v: want an error", args)
		}
	}
}
