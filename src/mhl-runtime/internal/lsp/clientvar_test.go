package lsp

import "testing"

func TestExtensionClientCompletion(t *testing.T) {
	const head = "extension queue Jobs {}\nworkflow W {\n step S {\n"
	for _, tc := range []struct{ name, src, want string }{
		{"methods of a client", head + "  var c = Jobs with { url: \"x\" }\n  c.§\n }\n}\n", "push"},
		{"methods of a derived client", head + "  var c = Jobs with { url: \"x\" }\n  var d = c with { mode: \"fifo\" }\n  d.§\n }\n}\n", "push"},
		{"properties", head + "  var c = Jobs with { § }\n }\n}\n", "headers"},
		{"properties of a derived client", head + "  var c = Jobs with { url: \"x\" }\n  var d = c with {\n   §\n  }\n }\n}\n", "headers"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src, pos := posAtMarker(t, tc.src)
			if items := completionAt("", src, pos); !hasLabel(items, tc.want) {
				t.Fatalf("no %q in %+v", tc.want, items)
			}
		})
	}
	src, pos := posAtMarker(t, head+"  var c = Jobs with { url: \"x\" }\n  c.push(§)\n }\n}\n")
	if help := signatureHelpAt("", src, pos); help == nil || help.Signatures[0].Label != "push(message: string, priority?: number): string" {
		t.Fatalf("signature help = %+v", help)
	}
}
