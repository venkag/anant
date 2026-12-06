package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadAndLayeredEnv(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, ".env"), []byte("# comment\nexport BASE=root\nQUOTED=\"a ${BASE} b\"\nLITERAL='$BASE'\nTRAIL=x # note\n"), 0o644)
	os.MkdirAll(filepath.Join(dir, "api"), 0o755)
	os.WriteFile(filepath.Join(dir, "api", "api.env"), []byte("PORT=9000\n"), 0o644)
	cfgPath := filepath.Join(dir, "anant.yaml")
	os.WriteFile(cfgPath, []byte(`
env_files:
  - .env
  - missing.env?
env: {GLOBAL: g-$BASE}
groups:
  - name: be
    env: {LEVEL: group}
    terminals:
      - name: api
        cwd: api
        env_files: [api.env]
        env: {LEVEL: term, URL: "http://localhost:$PORT"}
        command: run
`), 0o644)

	c, err := Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	g, _ := c.Group("be")
	env, err := c.TerminalEnv(g, &g.Terminals[0])
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"BASE": "root", "QUOTED": "a root b", "LITERAL": "$BASE", "TRAIL": "x",
		"GLOBAL": "g-root", "LEVEL": "term", "URL": "http://localhost:9000",
		"ANANT_GROUP": "be", "ANANT_TERMINAL": "api",
	}
	got := env.Overrides()
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
	if d := c.TerminalDir(g, &g.Terminals[0]); d != filepath.Join(dir, "api") {
		t.Errorf("terminal dir = %s", d)
	}
}

func TestValidate(t *testing.T) {
	no := false
	cases := map[string]Config{
		"dup group":   {Groups: []Group{{Name: "a"}, {Name: "a"}}},
		"dup term":    {Groups: []Group{{Name: "a", Terminals: []Terminal{{Name: "x"}, {Name: "x"}}}}},
		"bad restart": {Groups: []Group{{Name: "a", Terminals: []Terminal{{Name: "x", Restart: "sometimes"}}}}},
		"no command":  {Groups: []Group{{Name: "a", Terminals: []Terminal{{Name: "x", Interactive: &no}}}}},
	}
	for name, c := range cases {
		if c.Validate() == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestMergeAITools(t *testing.T) {
	out := mergeAITools(DefaultAITools, []AITool{{Name: "claude", ResumeLast: "claude -c"}, {Name: "mine"}})
	var claude, mine *AITool
	for i := range out {
		switch out[i].Name {
		case "claude":
			claude = &out[i]
		case "mine":
			mine = &out[i]
		}
	}
	if claude == nil || claude.ResumeLast != "claude -c" || claude.Match[0] != "claude" {
		t.Errorf("claude override not applied: %+v", claude)
	}
	if mine == nil || mine.Match[0] != "mine" {
		t.Errorf("custom tool missing: %+v", mine)
	}
}
