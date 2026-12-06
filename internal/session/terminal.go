// Package session runs groups of pty-backed terminals.
package session

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/creack/pty"
	"github.com/venkag/anant/internal/vt10x"

	"github.com/venkag/anant/internal/config"
	"github.com/venkag/anant/internal/hooks"
	"github.com/venkag/anant/internal/state"
)

// Status is the lifecycle state of a terminal.
type Status int

const (
	StatusPending Status = iota
	StatusRunning
	StatusExited
	StatusStopped
	StatusFailed
)

func (s Status) String() string {
	return [...]string{"pending", "running", "exited", "stopped", "failed"}[s]
}

// ActivityWindow is how recently a terminal must have produced output to count as busy.
const ActivityWindow = 2 * time.Second

// Terminal is a single pty + virtual terminal emulator.
type Terminal struct {
	Group string
	Name  string
	Spec  config.Terminal
	AdHoc bool
	// Supervisor marks the AI session that diagnoses terminated terminals.
	Supervisor bool

	shell string
	dir   string
	env   *config.Env

	notify func()
	// onExit is called when the terminal's process terminates on its own (not when
	// anant stops it). code is -1 and known false when the exit code is unavailable.
	onExit func(t *Terminal, code int, known bool)

	mu         sync.Mutex
	vt         vt10x.Terminal
	pty        *os.File
	cmd        *exec.Cmd
	status     Status
	exitCode   int
	startErr   error
	startedAt  time.Time
	lastOutput time.Time
	cols, rows int
	done       chan struct{}
	stopping   bool
	restarts   int
	// resume replaces Spec.Command for the next start (AI session restore).
	resume string
	ai     *state.AISession
	// scroll is how many lines the view is scrolled back into history (0 = live).
	scroll int
	// typedAt is when the init commands and command finished being typed.
	typedAt time.Time
	// cmdSeen records that the typed command has been seen running under the shell.
	cmdSeen bool
}

func newTerminal(group string, spec config.Terminal, adhoc bool, shell, dir string, env *config.Env, notify func()) *Terminal {
	return &Terminal{
		Group: group, Name: spec.Name, Spec: spec, AdHoc: adhoc,
		shell: shell, dir: dir, env: env, notify: notify,
		cols: 80, rows: 24,
		vt: vt10x.New(vt10x.WithSize(80, 24)),
	}
}

// Start launches the terminal's shell / command.
func (t *Terminal) Start() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.status == StatusRunning {
		return nil
	}
	t.stopping = false
	t.startErr = nil

	command := t.Spec.Command
	resuming := t.resume != ""
	if resuming {
		command = t.resume
		t.resume = ""
	}

	var cmd *exec.Cmd
	var typed []string // lines typed into an interactive shell once it is ready
	if t.Spec.IsInteractive() || resuming {
		cmd = exec.Command(t.shell, shellArgs(t.shell)...)
		typed = append(typed, t.Spec.Init...)
		if command != "" {
			typed = append(typed, command)
		}
	} else {
		// Braces (not exec) so compound commands like "a; exit 3" keep their exit status.
		parts := append(append([]string(nil), t.Spec.Init...), "{ "+command+"\n}")
		cmd = exec.Command(t.shell, "-c", strings.Join(parts, " && "))
	}
	cmd.Dir = t.dir
	cmd.Env = append(t.env.Environ(), "TERM=xterm-256color", "COLORTERM=truecolor")

	f, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: uint16(t.cols), Rows: uint16(t.rows)})
	if err != nil {
		t.status = StatusFailed
		t.startErr = err
		t.vt.Write([]byte(fmt.Sprintf("\x1b[31manant: failed to start: %v\x1b[0m\r\n", err)))
		return err
	}
	t.vt = vt10x.New(vt10x.WithWriter(f), vt10x.WithSize(t.cols, t.rows))
	t.scroll = 0
	t.pty = f
	t.cmd = cmd
	t.status = StatusRunning
	t.exitCode = 0
	t.startedAt = time.Now()
	t.lastOutput = time.Time{}
	t.typedAt = time.Time{}
	t.cmdSeen = false
	t.done = make(chan struct{})

	ready := make(chan struct{})
	go t.readLoop(f, t.vt, ready)
	go t.waitLoop(cmd, f, t.done)
	if len(typed) > 0 {
		go t.typeWhenReady(f, ready, typed)
	}
	return nil
}

func shellArgs(shell string) []string {
	switch filepath.Base(shell) {
	case "zsh", "bash", "fish":
		return []string{"-l"}
	}
	return nil
}

// typeWhenReady waits for the shell to print its prompt (first output followed by a short
// quiet period) and then types the init commands and long-running command.
func (t *Terminal) typeWhenReady(f *os.File, ready <-chan struct{}, lines []string) {
	select {
	case <-ready:
	case <-time.After(5 * time.Second):
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		t.mu.Lock()
		quiet := time.Since(t.lastOutput) > 250*time.Millisecond
		t.mu.Unlock()
		if quiet {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	for _, l := range lines {
		if _, err := f.Write([]byte(l + "\r")); err != nil {
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.mu.Lock()
	t.typedAt = time.Now()
	t.mu.Unlock()
}

func (t *Terminal) readLoop(f *os.File, vt vt10x.Terminal, ready chan struct{}) {
	buf := make([]byte, 32*1024)
	var carry []byte
	first := true
	for {
		n, err := f.Read(buf)
		if n > 0 {
			data := append(carry, buf[:n]...)
			// Hold back an incomplete trailing UTF-8 sequence for the next read.
			cut := len(data)
			for i := len(data) - 1; i >= 0 && i >= len(data)-utf8.UTFMax; i-- {
				if utf8.RuneStart(data[i]) {
					if !utf8.FullRune(data[i:]) {
						cut = i
					}
					break
				}
			}
			vt.Lock()
			h0 := vt.HistoryLen()
			vt.Unlock()
			vt.Write(data[:cut])
			vt.Lock()
			grew := vt.HistoryLen() - h0
			vt.Unlock()
			carry = append([]byte(nil), data[cut:]...)
			t.mu.Lock()
			t.lastOutput = time.Now()
			if t.scroll > 0 && grew > 0 {
				t.scroll += grew // keep a scrolled-back view anchored on the same lines
			}
			t.mu.Unlock()
			if first {
				first = false
				close(ready)
			}
			t.notify()
		}
		if err != nil {
			if first {
				close(ready)
			}
			return
		}
	}
}

func (t *Terminal) waitLoop(cmd *exec.Cmd, f *os.File, done chan struct{}) {
	err := cmd.Wait()
	code := 0
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		code = ee.ExitCode()
	} else if err != nil {
		code = -1
	}
	t.mu.Lock()
	t.exitCode = code
	if t.stopping {
		t.status = StatusStopped
	} else {
		t.status = StatusExited
	}
	t.ai = nil
	stopped := t.stopping
	restart := !t.stopping && !t.Spec.IsInteractive() &&
		(t.Spec.Restart == "always" || (t.Spec.Restart == "on-failure" && code != 0))
	t.mu.Unlock()
	f.Close()
	close(done)

	msg := fmt.Sprintf("\r\n\x1b[2m[anant] process exited with code %d", code)
	if restart {
		msg += ", restarting"
	} else {
		msg += " — press enter to close, r to restart"
	}
	t.vt.Write([]byte(msg + "\x1b[0m\r\n"))
	t.notify()
	if !stopped && t.onExit != nil {
		t.onExit(t, code, true)
	}

	if restart {
		t.mu.Lock()
		t.restarts++
		delay := time.Duration(min(t.restarts, 10)) * time.Second
		t.mu.Unlock()
		time.Sleep(delay)
		t.mu.Lock()
		cancelled := t.stopping
		t.mu.Unlock()
		if !cancelled {
			t.Start()
		}
	}
}

// Stop terminates the terminal's process tree and then runs its deinit commands.
func (t *Terminal) Stop(ctx context.Context, timeout time.Duration, out io.Writer) error {
	t.mu.Lock()
	running := t.status == StatusRunning
	t.stopping = true
	cmd, done := t.cmd, t.done
	t.mu.Unlock()

	if running && cmd != nil && cmd.Process != nil {
		pid := cmd.Process.Pid
		descendants := descendantPIDs(pid)
		syscall.Kill(pid, syscall.SIGHUP)
		for _, d := range descendants {
			syscall.Kill(d, syscall.SIGTERM)
		}
		select {
		case <-done:
		case <-time.After(timeout):
			for _, d := range append(descendants, pid) {
				syscall.Kill(d, syscall.SIGKILL)
			}
			select {
			case <-done:
			case <-time.After(time.Second):
			}
		}
	}
	if len(t.Spec.Deinit) == 0 {
		return nil
	}
	if out == nil {
		out = t.vtWriter()
	}
	return hooks.Run(ctx, hooks.Spec{
		Label:    t.Group + "/" + t.Name + " deinit",
		Shell:    t.shell,
		Dir:      t.dir,
		Env:      t.env.Environ(),
		Commands: t.Spec.Deinit,
		Timeout:  timeout * 10,
	}, out)
}

// vtWriter writes into the terminal display, translating \n to \r\n.
func (t *Terminal) vtWriter() io.Writer {
	return writerFunc(func(p []byte) (int, error) {
		t.mu.Lock()
		vt := t.vt
		t.mu.Unlock()
		vt.Write([]byte(strings.ReplaceAll(string(p), "\n", "\r\n")))
		t.notify()
		return len(p), nil
	})
}

type writerFunc func([]byte) (int, error)

func (w writerFunc) Write(p []byte) (int, error) { return w(p) }

// Write sends input to the terminal.
func (t *Terminal) Write(p []byte) {
	t.mu.Lock()
	f := t.pty
	running := t.status == StatusRunning
	t.mu.Unlock()
	if running && f != nil {
		f.Write(p)
	}
}

// Resize updates the pty and emulator dimensions.
func (t *Terminal) Resize(cols, rows int) {
	if cols < 2 || rows < 2 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if cols == t.cols && rows == t.rows {
		return
	}
	t.cols, t.rows = cols, rows
	t.vt.Resize(cols, rows)
	if t.pty != nil && t.status == StatusRunning {
		pty.Setsize(t.pty, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
	}
}

// Info is a snapshot of terminal state for display.
type Info struct {
	Status   Status
	ExitCode int
	PID      int
	Busy     bool
	AI       *state.AISession
	Title    string
	Command  string
}

// Info returns a snapshot of the terminal.
func (t *Terminal) Info() Info {
	t.mu.Lock()
	defer t.mu.Unlock()
	i := Info{
		Status:   t.status,
		ExitCode: t.exitCode,
		Busy:     t.status == StatusRunning && time.Since(t.lastOutput) < ActivityWindow,
		AI:       t.ai,
		Command:  t.Spec.Command,
	}
	if t.cmd != nil && t.cmd.Process != nil && t.status == StatusRunning {
		i.PID = t.cmd.Process.Pid
	}
	i.Title = t.vt.Title()
	return i
}

// SetResume makes the next Start run cmd (in Cwd) instead of the configured command.
func (t *Terminal) SetResume(cwd, cmd string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if cwd != "" && cwd != t.dir {
		cmd = "cd " + shellQuote(cwd) + " && " + cmd
	}
	t.resume = cmd
}

func (t *Terminal) resuming() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.resume != ""
}

func (t *Terminal) setAI(s *state.AISession) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.ai = s
}

func (t *Terminal) pid() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.status != StatusRunning || t.cmd == nil || t.cmd.Process == nil {
		return 0
	}
	return t.cmd.Process.Pid
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// Ref is the terminal's "group/name" reference.
func (t *Terminal) Ref() string { return t.Group + "/" + t.Name }

// Dir is the terminal's configured working directory.
func (t *Terminal) Dir() string { return t.dir }

// Tail returns the last n non-blank lines of output (scrollback and screen) as plain text.
func (t *Terminal) Tail(n int) string {
	t.mu.Lock()
	vt := t.vt
	t.mu.Unlock()
	vt.Lock()
	defer vt.Unlock()
	cols, rows := vt.Size()
	var lines []string
	row := func(cell func(x int) vt10x.Glyph) string {
		var b strings.Builder
		for x := 0; x < cols; x++ {
			c := cell(x).Char
			if c == 0 || c < ' ' {
				c = ' '
			}
			b.WriteRune(c)
		}
		return strings.TrimRight(b.String(), " ")
	}
	for y := 0; y < vt.HistoryLen(); y++ {
		lines = append(lines, row(func(x int) vt10x.Glyph { return vt.HistoryCell(x, y) }))
	}
	for y := 0; y < rows; y++ {
		lines = append(lines, row(func(x int) vt10x.Glyph { return vt.Cell(x, y) }))
	}
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// Paste sends text as a bracketed paste followed by Enter, so multi-line text reaches
// an interactive program (such as an AI agent) as a single message.
func (t *Terminal) Paste(text string) {
	t.Write([]byte("\x1b[200~" + text + "\x1b[201~"))
	time.Sleep(150 * time.Millisecond)
	t.Write([]byte("\r"))
}

// Idle reports whether the terminal is running, has been up for a few seconds and has
// been quiet for a moment, i.e. an interactive program is waiting for input.
func (t *Terminal) Idle() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.status == StatusRunning && time.Since(t.startedAt) > 3*time.Second &&
		time.Since(t.lastOutput) > 1500*time.Millisecond
}

// commandExited tracks an interactive terminal's typed command through the process tree
// (the shell survives the command, so there is no exit status to wait for). It returns
// true once when a command that was seen running is gone.
func (t *Terminal) commandExited(hasChildren bool) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.typedAt.IsZero() || t.Spec.Command == "" || !t.Spec.IsInteractive() {
		return false
	}
	if hasChildren {
		t.cmdSeen = true
		return false
	}
	if t.cmdSeen {
		t.cmdSeen = false
		return true
	}
	return false
}
