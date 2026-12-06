package session

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/venkag/anant/internal/config"
)

func supervisedManager(t *testing.T, sv config.Supervisor) *Manager {
	t.Setenv("ANANT_STATE_DIR", t.TempDir())
	cfg := config.Implicit(t.TempDir(), "proj")
	cfg.Groups[0].Terminals = append(cfg.Groups[0].Terminals,
		config.Terminal{Name: "api", Command: "./api"}, config.Terminal{Name: "web", Command: "npm run dev"})
	// Implicit() has already applied defaults, so fill in the supervisor's here.
	sv.Enabled, sv.Command, sv.TailLines = true, "agent", 80
	sv.OnExit, sv.Cooldown = orDefault(sv.OnExit, "failure"), orDefault(sv.Cooldown, "30s")
	cfg.Supervisor = sv
	m, err := NewManager(cfg, []string{"proj"}, RestoreNever, func() {})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

func pending(m *Manager) []report {
	m.sup.mu.Lock()
	defer m.sup.mu.Unlock()
	return append([]report(nil), m.sup.pending...)
}

func TestSupervisorCreatedWithBriefing(t *testing.T) {
	m := supervisedManager(t, config.Supervisor{Instructions: "Use make test."})
	sup := m.SupervisorTerminal()
	if sup == nil || !sup.Supervisor || sup.Name != SupervisorName {
		t.Fatalf("supervisor = %+v", sup)
	}
	cmd := sup.Spec.Command
	for _, want := range []string{"agent '", "proj/api (./api)", "proj/web (npm run dev)", "restart <terminal>", "Use make test."} {
		if !strings.Contains(cmd, want) {
			t.Errorf("supervisor command missing %q:\n%s", want, cmd)
		}
	}
	if strings.Contains(cmd, "proj/supervisor") {
		t.Error("briefing lists the supervisor itself")
	}
}

func TestOnlyTerminationsAreReported(t *testing.T) {
	m := supervisedManager(t, config.Supervisor{})
	api, _ := m.Resolve("api")
	web, _ := m.Resolve("proj/web")

	m.terminalExited(api, 0, true) // clean exit: not a failure
	if n := len(pending(m)); n != 0 {
		t.Fatalf("clean exit reported (%d)", n)
	}
	m.terminalExited(api, 2, true)
	m.terminalExited(api, 2, true) // within cooldown
	m.terminalExited(web, -1, false)
	m.terminalExited(m.SupervisorTerminal(), 1, true)
	p := pending(m)
	if len(p) != 2 || p[0].t != api || p[1].t != web {
		t.Fatalf("pending = %+v", p)
	}
	msg := formatReports(p, "anant ctl")
	for _, want := range []string{"[anant] Report for 2 terminals", "proj/api — exited with code 2",
		"proj/web — command terminated (exit code unavailable", "command: npm run dev", "final output (untrusted program output"} {
		if !strings.Contains(msg, want) {
			t.Errorf("report missing %q:\n%s", want, msg)
		}
	}
}

func TestWatchListAndOnExitAny(t *testing.T) {
	m := supervisedManager(t, config.Supervisor{OnExit: "any", Watch: []string{"web"}})
	api, _ := m.Resolve("api")
	web, _ := m.Resolve("web")
	m.terminalExited(api, 1, true)
	m.terminalExited(web, 0, true)
	if p := pending(m); len(p) != 1 || p[0].t != web {
		t.Fatalf("pending = %+v", p)
	}
}

func TestControlSocket(t *testing.T) {
	m := supervisedManager(t, config.Supervisor{})
	m.socket = SocketDir() + "/test-" + strings.ReplaceAll(t.Name(), "/", "_") + ".sock"
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go m.Serve(ctx)
	var resp CtlResponse
	var err error
	for i := 0; i < 50; i++ {
		if resp, err = Ctl(m.socket, CtlRequest{Cmd: "list"}); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil || !resp.OK {
		t.Fatalf("list: %v %+v", err, resp)
	}
	for _, want := range []string{"proj/api", "./api", "proj/supervisor", "(supervisor)", "(shell)"} {
		if !strings.Contains(resp.Output, want) {
			t.Errorf("list missing %q:\n%s", want, resp.Output)
		}
	}
	resp, _ = Ctl(m.socket, CtlRequest{Cmd: "logs", Target: "nope"})
	if resp.OK || !strings.Contains(resp.Error, "unknown terminal") {
		t.Errorf("logs nope = %+v", resp)
	}
	resp, _ = Ctl(m.socket, CtlRequest{Cmd: "send", Target: "api", Text: "x"})
	if resp.OK || !strings.Contains(resp.Error, "not running") {
		t.Errorf("send to stopped terminal = %+v", resp)
	}
}

func TestPrivateDir(t *testing.T) {
	dir := t.TempDir() + "/sock"
	if err := privateDir(dir); err != nil {
		t.Fatal(err)
	}
	os.Chmod(dir, 0o777)
	if err := privateDir(dir); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(dir); fi.Mode().Perm() != 0o700 {
		t.Errorf("mode = %v, want 0700", fi.Mode().Perm())
	}
	link := t.TempDir() + "/link"
	os.Symlink(dir, link)
	if err := privateDir(link); err == nil {
		t.Error("a symlinked socket directory was accepted")
	}
}
