package state

import (
	"os"
	"testing"
)

func TestSaveLoadPremature(t *testing.T) {
	t.Setenv("ANANT_STATE_DIR", t.TempDir())
	g := &GroupState{Group: "be", PID: 999999, Running: true,
		Terminals: []TerminalState{{Name: "agent", AI: &AISession{Tool: "claude", SessionID: "s1"}}, {Name: "web"}}}
	if err := Save(g); err != nil {
		t.Fatal(err)
	}
	got, err := Load("be")
	if err != nil || got == nil {
		t.Fatal(err)
	}
	if !got.Premature() || got.Alive() {
		t.Error("dead running pid should be premature, not alive")
	}
	if ai := got.AISessions(); len(ai) != 1 || ai[0].AI.SessionID != "s1" {
		t.Errorf("ai sessions = %+v", ai)
	}
	got.CleanExit, got.Running = true, false
	if got.Premature() {
		t.Error("clean exit is not premature")
	}
	got.CleanExit, got.Running, got.PID = false, true, os.Getppid()
	if !got.Alive() {
		t.Error("live pid should be alive")
	}
	if err := Delete("be"); err != nil {
		t.Fatal(err)
	}
	if g, _ := Load("be"); g != nil {
		t.Error("expected deleted")
	}
}

func TestMigrateLegacy(t *testing.T) {
	base := t.TempDir()
	t.Setenv("ANANT_STATE_DIR", "")
	t.Setenv("XDG_STATE_HOME", base)
	os.MkdirAll(base+"/varga/sessions", 0o755)
	os.WriteFile(base+"/varga/sessions/old.json", []byte(`{"group":"old"}`), 0o644)
	if g, err := Load("old"); err != nil || g == nil || g.Group != "old" {
		t.Fatalf("legacy state not migrated: %v %+v", err, g)
	}
	if _, err := os.Stat(base + "/varga"); !os.IsNotExist(err) {
		t.Error("legacy dir still present")
	}
}
