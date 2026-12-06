//go:build e2e

// End-to-end test: drives the real anant binary in a pty.
// Run with: go test -tags e2e -run TestE2E -v .
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
	"github.com/venkag/anant/internal/vt10x"
)

type harness struct {
	t   *testing.T
	cmd *exec.Cmd
	f   *os.File
	vt  vt10x.Terminal
}

func start(t *testing.T, bin, dir string, env []string, args ...string) *harness {
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	cmd.Env = env
	f, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: 140, Rows: 40})
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, cmd: cmd, f: f, vt: vt10x.New(vt10x.WithWriter(f), vt10x.WithSize(140, 40))}
	go func() {
		buf := make([]byte, 8192)
		for {
			n, err := f.Read(buf)
			if n > 0 {
				h.vt.Write(buf[:n])
			}
			if err != nil {
				return
			}
		}
	}()
	return h
}

func (h *harness) screen() string {
	return h.vt.String() // String locks internally
}

func (h *harness) waitFor(s string, d time.Duration) {
	h.t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if strings.Contains(h.screen(), s) {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	h.t.Fatalf("timed out waiting for %q; screen:\n%s", s, h.screen())
}

// click finds label on screen and clicks its first cell.
func (h *harness) click(label string) {
	h.t.Helper()
	h.waitFor(label, 3*time.Second)
	for y, line := range strings.Split(h.screen(), "\n") {
		if i := strings.Index(line, label); i >= 0 {
			x := len([]rune(line[:i]))
			h.send(fmt.Sprintf("\x1b[<0;%d;%dM\x1b[<0;%d;%dm", x+1, y+1, x+1, y+1))
			return
		}
	}
}

func (h *harness) send(s string) { h.f.Write([]byte(s)); time.Sleep(150 * time.Millisecond) }

func TestE2E(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "anant")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	fake := filepath.Join(root, "bin")
	os.MkdirAll(fake, 0o755)
	os.WriteFile(filepath.Join(fake, "claude"), []byte("#!/bin/sh\necho \"FAKE CLAUDE args:$*\"\necho \"FOO=$FOO\"\nsleep 1000\n"), 0o755)
	clip := filepath.Join(root, "clip")
	for _, tool := range []string{"pbcopy", "wl-copy", "xclip"} { // whichever the OS uses
		os.WriteFile(filepath.Join(fake, tool), []byte("#!/bin/sh\ncat > "+clip+"\n"), 0o755)
	}
	proj := filepath.Join(root, "proj")
	os.MkdirAll(proj, 0o755)
	os.WriteFile(filepath.Join(proj, ".env"), []byte("FOO=from-envfile\n"), 0o644)
	log := filepath.Join(root, "log")
	cfgFile := filepath.Join(root, "anant.yaml")
	os.WriteFile(cfgFile, []byte(`
shell: /bin/sh
env:
  PATH: `+fake+`:${PATH}
init:
  - echo global-init >> `+log+`
deinit:
  - echo global-deinit >> `+log+`
groups:
  - name: work
    cwd: proj
    env_files:
      - .env
    init:
      - echo group-init >> `+log+`
    deinit:
      - echo group-deinit >> `+log+`
    terminals:
      - name: agent
        init:
          - echo agent-init-ran
      - name: tick
        command: while true; do echo "tick $FOO"; sleep 1; done
        deinit:
          - echo tick-deinit >> `+log+`
`), 0o644)
	stateDir := filepath.Join(root, "state")
	env := append(os.Environ(), "PATH="+fake+":"+os.Getenv("PATH"), "ANANT_STATE_DIR="+stateDir, "TERM=xterm-256color", "SHELL=/bin/sh")

	// Run 1: start an AI session, then kill anant abruptly (premature close).
	h := start(t, bin, root, env, "-c", cfgFile)
	h.waitFor("agent-init-ran", 10*time.Second)
	h.send("claude\r")
	h.waitFor("FAKE CLAUDE args:", 5*time.Second)
	h.waitFor("FOO=from-envfile", 2*time.Second)
	h.waitFor("AI SESSIONS", 1*time.Second)
	h.waitFor("◇ agent", 6*time.Second) // detected by the poller
	h.send("\x07")                      // ctrl+g → sidebar
	h.send("j")
	h.waitFor("tick from-envfile", 5*time.Second)
	t.Logf("run 1 screen:\n%s", h.screen())

	var st struct {
		CleanExit bool `json:"clean_exit"`
		Terminals []struct {
			Name string
			AI   *struct{ Tool string }
		}
	}
	data, _ := os.ReadFile(filepath.Join(stateDir, "work.json"))
	json.Unmarshal(data, &st)
	if len(st.Terminals) == 0 || st.Terminals[0].AI == nil || st.Terminals[0].AI.Tool != "claude" {
		t.Fatalf("AI session not persisted: %s", data)
	}
	h.cmd.Process.Signal(syscall.SIGKILL)
	h.cmd.Wait()
	// Clean up the orphaned children of the killed run.
	exec.Command("pkill", "-f", "sleep 1000").Run()
	exec.Command("pkill", "-f", "tick \\$FOO").Run()

	// Run 2: the AI session must be resumed automatically.
	h = start(t, bin, root, env, "-c", cfgFile)
	h.waitFor("resumed AI sessions: work/agent", 10*time.Second)
	h.waitFor("FAKE CLAUDE args:--continue", 8*time.Second)

	// Clicking the directory label (header row, right after "work › agent  ") copies it.
	h.send("\x1b[<0;50;1M\x1b[<0;50;1m")
	h.waitFor("copied directory", 3*time.Second)
	if b, _ := os.ReadFile(clip); !strings.HasSuffix(strings.TrimSpace(string(b)), "/proj") {
		t.Errorf("clipboard after dir click = %q", b)
	}

	// Drag across the first terminal line selects and copies it.
	h.send("\x1b[<0;34;2M")
	h.send("\x1b[<32;45;2M")
	h.send("\x1b[<0;45;2m")
	h.waitFor("copied selection", 3*time.Second)
	if b, _ := os.ReadFile(clip); len(b) == 0 || strings.Contains(string(b), "/proj") {
		t.Errorf("clipboard after drag = %q", b)
	} else {
		t.Logf("selection copied: %q", b)
	}

	// Keyboard: sidebar mode + c copies the directory too.
	h.send("\x07")
	h.send("c")
	h.waitFor("copied directory", 3*time.Second)

	// A new shell that exits is closed by pressing enter.
	h.send("n")
	h.waitFor("shell-1", 3*time.Second)
	time.Sleep(time.Second) // let the shell print its prompt
	h.send("exit\r")
	h.waitFor("press enter to close", 5*time.Second)
	h.send("\r")
	h.waitFor("closed work/shell-1", 3*time.Second)
	if strings.Contains(h.screen(), "shell-1 +") {
		t.Errorf("shell-1 still listed:\n%s", h.screen())
	}
	h.send("\x07")

	// Clean quit: deinit hooks run, state marked clean.
	h.send("q") // quits immediately, no confirmation
	done := make(chan error, 1)
	go func() { done <- h.cmd.Wait() }()
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("anant did not exit")
	}
	logData, _ := os.ReadFile(log)
	for _, want := range []string{"global-init", "group-init", "tick-deinit", "group-deinit", "global-deinit"} {
		if !strings.Contains(string(logData), want) {
			t.Errorf("hook %q did not run; log:\n%s", want, logData)
		}
	}
	data, _ = os.ReadFile(filepath.Join(stateDir, "work.json"))
	json.Unmarshal(data, &st)
	if !st.CleanExit {
		t.Errorf("expected clean exit: %s", data)
	}
}

func TestE2ENoConfig(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "anant")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	fake := filepath.Join(root, "bin")
	os.MkdirAll(fake, 0o755)
	os.WriteFile(filepath.Join(fake, "claude"), []byte("#!/bin/sh\necho \"FAKE CLAUDE args:$*\"\nsleep 1000\n"), 0o755)
	work := filepath.Join(root, "myproj")
	os.MkdirAll(work, 0o755)
	home := filepath.Join(root, "home")
	os.MkdirAll(home, 0o755)
	// A config file that is present but not pointed to must be ignored.
	os.WriteFile(filepath.Join(work, "anant.yaml"), []byte("groups:\n  - name: ignored\n"), 0o644)
	env := append(os.Environ(), "HOME="+home, "PATH="+fake+":"+os.Getenv("PATH"),
		"ANANT_STATE_DIR="+filepath.Join(root, "state"), "TERM=xterm-256color", "SHELL=/bin/sh")

	h := start(t, bin, work, env)
	h.waitFor("▾ myproj", 10*time.Second)
	h.waitFor("● shell", 3*time.Second)
	if strings.Contains(h.screen(), "ignored") {
		t.Fatal("unreferenced ./anant.yaml was loaded")
	}
	time.Sleep(time.Second)

	// Add a shell and close it with the mouse, without leaving terminal mode.
	h.click("+ new")
	h.waitFor("shell-1", 3*time.Second)
	h.click("✕ close")
	h.waitFor("closed myproj/shell-1", 3*time.Second)
	if !strings.Contains(h.screen(), "TERMINAL") {
		t.Fatal("clicking a button left terminal mode")
	}

	// Stop / start buttons.
	h.click("+ new")
	h.waitFor("shell-2", 3*time.Second)
	h.click("■ stop")
	h.waitFor("▶ start", 5*time.Second)
	h.click("▶ start")
	h.waitFor("■ stop", 5*time.Second)
	h.click("✕ close")
	h.waitFor("closed myproj/shell-2", 3*time.Second)

	// ctrl+/ commands: a /new shell, /go back to the first one, /close the new one.
	// A plain "/" typed in the terminal still reaches the shell.
	h.send("\x1f")
	h.waitFor("COMMAND", 2*time.Second)
	h.send("new\r")
	h.waitFor("shell-3", 3*time.Second)
	h.send("\x1f")
	h.send("go shell\r")
	h.waitFor("myproj › shell ", 3*time.Second)
	h.send("\x1f")
	h.send("go shell-3\r")
	h.waitFor("myproj › shell-3", 3*time.Second)
	h.send("\x1f")
	h.send("clo\t\r") // tab-completes to "close"
	h.waitFor("closed myproj/shell-3", 3*time.Second)
	time.Sleep(300 * time.Millisecond)
	h.send("echo /close-is-text\r")
	h.waitFor("│/close-is-text", 3*time.Second) // echoed by the shell at the start of a pane line

	// The wheel scrolls the scrollback instead of sending arrow keys to the shell.
	time.Sleep(500 * time.Millisecond)
	h.send("for i in $(seq 1 200); do echo row-$i; done\r")
	h.waitFor("row-200", 5*time.Second)
	for i := 0; i < 20; i++ {
		h.send("\x1b[<64;60;10M") // wheel up over the terminal pane
	}
	h.waitFor("⤓ latest", 3*time.Second)
	if sc := h.screen(); strings.Contains(sc, "^[[") || strings.Contains(sc, "row-200") {
		t.Fatalf("wheel did not scroll the view:\n%s", sc)
	}
	h.click("⤓ latest")
	h.waitFor("row-200", 3*time.Second)
	if strings.Contains(h.screen(), "⤓ latest") {
		t.Error("still scrolled back after clicking latest")
	}
	h.send("clear\r")

	// Start an agent in the remaining shell (typing goes straight to it) and crash anant.
	time.Sleep(500 * time.Millisecond)
	h.send("claude\r")
	h.waitFor("FAKE CLAUDE args:", 5*time.Second)
	h.waitFor("◇ shell", 6*time.Second)
	h.cmd.Process.Signal(syscall.SIGKILL)
	h.cmd.Wait()
	exec.Command("pkill", "-f", "sleep 1000").Run()

	list := exec.Command(bin, "list")
	list.Dir, list.Env = work, env
	out, _ := list.CombinedOutput()
	if !strings.Contains(string(out), "myproj") || !strings.Contains(string(out), "closed prematurely") {
		t.Errorf("list output:\n%s", out)
	}

	h = start(t, bin, work, env)
	h.waitFor("resumed AI sessions: myproj/shell", 10*time.Second)
	h.waitFor("FAKE CLAUDE args:--continue", 8*time.Second)
	if strings.Contains(h.screen(), "new shell") {
		t.Error("redundant new-shell button still shown")
	}
	h.click("quit anant")
	done := make(chan error, 1)
	go func() { done <- h.cmd.Wait() }()
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("anant did not exit")
	}
	exec.Command("pkill", "-f", "sleep 1000").Run()

	// The saved session can be deleted.
	del := exec.Command(bin, "delete", "myproj")
	del.Dir, del.Env = work, env
	if out, err := del.CombinedOutput(); err != nil || !strings.Contains(string(out), "deleted myproj") {
		t.Fatalf("delete: %v\n%s", err, out)
	}
	list = exec.Command(bin, "list")
	list.Dir, list.Env = work, env
	if out, _ := list.CombinedOutput(); strings.Contains(string(out), "myproj") {
		t.Errorf("session still listed after delete:\n%s", out)
	}
}

func TestE2ESupervisor(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "anant")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	fake := filepath.Join(root, "bin")
	os.MkdirAll(fake, 0o755)
	inbox := filepath.Join(root, "inbox")
	// A stand-in agent: records its briefing, then everything pasted into it.
	os.WriteFile(filepath.Join(fake, "fake-agent"), []byte("#!/bin/sh\necho \"$1\" > "+inbox+
		".briefing\necho AGENT READY\nexec cat >> "+inbox+"\n"), 0o755)
	cfgFile := filepath.Join(root, "anant.yaml")
	os.WriteFile(cfgFile, []byte(`
shell: /bin/sh
groups:
  - name: app
    terminals:
      - name: crasher
        command: echo boom-before-crash; exit 3
        interactive: false
      - name: svc
        command: sleep 3; echo svc-dying; false
      - name: healthy
        command: while true; do echo healthy-tick; sleep 1; done
supervisor:
  enabled: true
  command: fake-agent
  instructions: Run make test after fixing.
  cooldown: 1s
`), 0o644)
	env := append(os.Environ(), "PATH="+fake+":"+os.Getenv("PATH"),
		"ANANT_STATE_DIR="+filepath.Join(root, "state"), "TERM=xterm-256color", "SHELL=/bin/sh")
	h := start(t, bin, root, env, "-c", cfgFile)
	h.waitFor("◎ supervisor", 10*time.Second)

	readInbox := func(want string, d time.Duration) string {
		t.Helper()
		deadline := time.Now().Add(d)
		for {
			b, _ := os.ReadFile(inbox)
			if strings.Contains(string(b), want) {
				return string(b)
			}
			if time.Now().After(deadline) {
				t.Fatalf("supervisor never received %q; inbox:\n%s\nscreen:\n%s", want, b, h.screen())
			}
			time.Sleep(200 * time.Millisecond)
		}
	}

	got := readInbox("app/crasher — exited with code 3", 15*time.Second)
	if !strings.Contains(got, "boom-before-crash") || !strings.Contains(got, "[anant] Report") {
		t.Errorf("crash report lacks final output:\n%s", got)
	}
	got = readInbox("app/svc — command terminated (exit code unavailable", 15*time.Second)
	if !strings.Contains(got, "svc-dying") {
		t.Errorf("interactive report lacks final output:\n%s", got)
	}
	if strings.Contains(got, "app/healthy") || strings.Contains(got, "healthy-tick") {
		t.Errorf("a running terminal's output was sent to the supervisor:\n%s", got)
	}

	brief, _ := os.ReadFile(inbox + ".briefing")
	for _, want := range []string{"anant supervisor", "app/crasher", "restart <terminal>", "Run make test after fixing."} {
		if !strings.Contains(string(brief), want) {
			t.Errorf("briefing missing %q: %s", want, brief)
		}
	}

	// anant ctl, as the agent would use it.
	ctl := func(args ...string) string {
		c := exec.Command(bin, append([]string{"ctl"}, args...)...)
		c.Env = append(env, "ANANT_SOCKET="+filepath.Join(os.TempDir(), fmt.Sprintf("anant-%d", os.Getuid()), fmt.Sprintf("%d.sock", h.cmd.Process.Pid)))
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("anant ctl %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	if out := ctl("list"); !strings.Contains(out, "app/crasher") || !strings.Contains(out, "exited(3)") || !strings.Contains(out, "(supervisor)") {
		t.Errorf("ctl list:\n%s", out)
	}
	if out := ctl("logs", "crasher", "--lines", "5"); !strings.Contains(out, "boom-before-crash") {
		t.Errorf("ctl logs:\n%s", out)
	}
	if out := ctl("restart", "app/crasher"); !strings.Contains(out, "restarted app/crasher") {
		t.Errorf("ctl restart:\n%s", out)
	}

	// The diagnose button sends a terminated terminal's output on request.
	time.Sleep(1500 * time.Millisecond) // past the cooldown for the restart's crash
	h.click("crasher")
	h.click("◎ diagnose")
	readInbox("diagnosis requested by the user", 15*time.Second)

	h.send("\x07")
	h.send("q")
	done := make(chan error, 1)
	go func() { done <- h.cmd.Wait() }()
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("anant did not exit")
	}
}
