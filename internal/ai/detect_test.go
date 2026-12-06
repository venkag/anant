package ai

import (
	"testing"

	"github.com/venkag/anant/internal/config"
)

func TestExecutable(t *testing.T) {
	cases := map[string]string{
		"claude --continue":                          "claude",
		"node /opt/homebrew/bin/claude":              "claude",
		"node --no-warnings /usr/lib/codex/codex.js": "codex",
		"-zsh":                       "zsh",
		"/bin/zsh -l":                "zsh",
		"/bin/sh /opt/bin/claude":    "claude",
		"python3 /home/me/bin/aider": "aider",
		"uv run aider":               "aider",
	}
	for in, want := range cases {
		if got := executable(in); got != want {
			t.Errorf("executable(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFindShallowest(t *testing.T) {
	tb := &Table{byPID: map[int]Process{}, children: map[int][]int{}}
	add := func(pid, ppid int, args string) {
		tb.byPID[pid] = Process{PID: pid, PPID: ppid, Args: args}
		tb.children[ppid] = append(tb.children[ppid], pid)
	}
	add(10, 1, "-zsh")
	add(11, 10, "node /usr/local/bin/codex resume 0199a1b2-c3d4")
	add(12, 11, "/usr/local/lib/codex/codex")
	add(20, 1, "-zsh")
	add(21, 20, "vim")

	m := tb.Find(10, config.DefaultAITools)
	if m == nil || m.Process.PID != 11 || m.Tool.Name != "codex" {
		t.Fatalf("got %+v", m)
	}
	if m.SessionID != "0199a1b2-c3d4" {
		t.Errorf("session id = %q", m.SessionID)
	}
	if tb.Find(20, config.DefaultAITools) != nil {
		t.Error("vim detected as AI")
	}
	if d := tb.Descendants(10); len(d) != 2 {
		t.Errorf("descendants = %v", d)
	}
}

func TestResumeCommand(t *testing.T) {
	tools := config.DefaultAITools
	if got := ResumeCommand(tools, "claude", "abc"); got != "claude --resume abc" {
		t.Error(got)
	}
	if got := ResumeCommand(tools, "claude", ""); got != "claude --continue" {
		t.Error(got)
	}
	if got := ResumeCommand(tools, "unknown", ""); got != "unknown" {
		t.Error(got)
	}
	// Ids that could inject shell syntax are never put on the command line.
	for _, bad := range []string{"x; rm -rf ~", "id\nwhoami", "$(id)", "-rf", "a b"} {
		if got := ResumeCommand(tools, "claude", bad); got != "claude --continue" {
			t.Errorf("ResumeCommand(%q) = %q", bad, got)
		}
	}
}
