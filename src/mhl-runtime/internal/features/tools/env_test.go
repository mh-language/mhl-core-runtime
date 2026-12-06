package tools

import (
	"reflect"
	"strings"
	"testing"
)

func TestEnvEnviron(t *testing.T) {
	base := []string{"PATH=/bin", "HOME=/home/u", "SEGREDO=valor", "PWD=/old"}
	cases := []struct {
		name string
		env  Env
		dir  string
		goos string
		want []string
	}{
		{"remove", Env{Remove: []string{"SEGREDO"}}, "", "linux",
			[]string{"PATH=/bin", "HOME=/home/u", "PWD=/old"}},
		{"set overrides and adds", Env{Set: map[string]string{"HOME": "/tmp", "A": "1"}}, "", "linux",
			[]string{"PATH=/bin", "SEGREDO=valor", "PWD=/old", "A=1", "HOME=/tmp"}},
		{"clear keeps only set", Env{Clear: true, Set: map[string]string{"A": "1"}}, "/work", "linux",
			[]string{"A=1"}},
		{"clear alone is empty", Env{Clear: true}, "", "linux", []string{}},
		{"inherited PWD follows dir", Env{Remove: []string{"SEGREDO"}}, "/work", "linux",
			[]string{"PATH=/bin", "HOME=/home/u", "PWD=/work"}},
		{"names are exact off Windows", Env{Remove: []string{"segredo"}}, "", "linux", base},
		{"names fold on Windows", Env{Remove: []string{"segredo"}, Set: map[string]string{"Path": `C:\bin`}}, `C:\work`, "windows",
			[]string{"HOME=/home/u", "PWD=/old", `Path=C:\bin`}},
	}
	for _, c := range cases {
		got := c.env.environ(append([]string(nil), base...), c.dir, c.goos)
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: environ = %q, want %q", c.name, got, c.want)
		}
	}
	if (Env{}).Environ("/x") != nil {
		t.Error("zero Env must inherit (nil), not build an environment")
	}
}

func TestEnvValidate(t *testing.T) {
	bad := map[string]Env{
		"empty name":    {Set: map[string]string{"": "x"}},
		"= in name":     {Remove: []string{"A=B"}},
		"NUL in value":  {Set: map[string]string{"A": "x\x00y"}},
		"set & removed": {Set: map[string]string{"A": "1"}, Remove: []string{"A"}},
	}
	for name, env := range bad {
		err := env.Validate()
		if err == nil {
			t.Errorf("%s: Validate accepted %+v", name, env)
			continue
		}
		if strings.Contains(err.Error(), "x\x00y") {
			t.Errorf("%s: error leaks the value: %v", name, err)
		}
	}
	if err := (Env{Clear: true, Remove: []string{"B"}, Set: map[string]string{"A": "1"}}).Validate(); err != nil {
		t.Errorf("valid Env: %v", err)
	}
}
