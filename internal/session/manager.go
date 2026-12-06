package session

import (
	"context"
	"fmt"
	"io"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/venkag/anant/internal/ai"
	"github.com/venkag/anant/internal/config"
	"github.com/venkag/anant/internal/hooks"
	"github.com/venkag/anant/internal/state"
)

// RestoreMode controls whether recorded AI sessions are resumed.
type RestoreMode int

const (
	// RestoreAuto resumes AI sessions only if the previous run ended prematurely.
	RestoreAuto RestoreMode = iota
	RestoreAlways
	RestoreNever
)

// StopTimeout is how long a terminal gets to exit before it is killed.
const StopTimeout = 3 * time.Second

// Group is a running group of terminals.
type Group struct {
	Name      string
	Spec      *config.Group
	Terminals []*Terminal
	// Restored lists terminals whose AI sessions were resumed at startup.
	Restored []string

	dir   string
	env   *config.Env
	state *state.GroupState
}

// Manager owns all running groups.
type Manager struct {
	cfg    *config.Config
	notify func()

	mu     sync.Mutex
	groups []*Group
	cwds   map[*Terminal]string
	adhocN int
	// closing tracks terminals removed but still stopping / running deinit.
	closing sync.WaitGroup

	sup    *supervisor
	msgs   chan string
	socket string
}

// NewManager prepares (but does not start) the named groups.
func NewManager(cfg *config.Config, names []string, restore RestoreMode, notify func()) (*Manager, error) {
	m := &Manager{cfg: cfg, notify: notify, cwds: map[*Terminal]string{},
		sup:  &supervisor{last: map[string]time.Time{}},
		msgs: make(chan string, 32), socket: SocketPath(os.Getpid())}
	for _, n := range names {
		spec, ok := cfg.Group(n)
		if !ok {
			return nil, fmt.Errorf("unknown group %q", n)
		}
		prev, err := state.Load(n)
		if err != nil {
			return nil, fmt.Errorf("group %q: load state: %w", n, err)
		}
		if prev != nil && prev.Alive() {
			return nil, fmt.Errorf("group %q is already running in anant pid %d", n, prev.PID)
		}
		g, err := m.prepareGroup(spec, prev, restore)
		if err != nil {
			return nil, err
		}
		m.groups = append(m.groups, g)
	}
	// The supervisor's briefing lists every terminal, so it is built once all groups exist.
	if t := m.SupervisorTerminal(); t != nil {
		if !t.resuming() {
			t.Spec.Command = m.supervisorCommand()
		}
	} else if cfg.Supervisor.Enabled {
		m.createSupervisor()
	}
	return m, nil
}

// wire connects a new terminal to the manager.
func (m *Manager) wire(t *Terminal) *Terminal {
	t.env.Set("ANANT_SOCKET", m.socket)
	t.onExit = m.terminalExited
	return t
}

func (m *Manager) prepareGroup(spec *config.Group, prev *state.GroupState, restore RestoreMode) (*Group, error) {
	env, err := m.cfg.GroupEnv(spec)
	if err != nil {
		return nil, err
	}
	g := &Group{Name: spec.Name, Spec: spec, dir: m.cfg.GroupDir(spec), env: env}
	for i := range spec.Terminals {
		ts := spec.Terminals[i]
		tenv, err := m.cfg.TerminalEnv(spec, &ts)
		if err != nil {
			return nil, err
		}
		g.Terminals = append(g.Terminals, m.wire(newTerminal(spec.Name, ts, false, m.cfg.Shell, m.cfg.TerminalDir(spec, &ts), tenv, m.notify)))
	}

	doRestore := prev != nil && (restore == RestoreAlways || (restore == RestoreAuto && prev.Premature()))
	if doRestore {
		for _, ps := range prev.Terminals {
			t := g.terminal(ps.Name)
			if t == nil && ps.AdHoc {
				t = m.newAdHoc(g, ps.Name, ps.Cwd)
			}
			if t != nil && ps.Supervisor {
				m.makeSupervisor(t, false)
			}
			if t == nil || ps.AI == nil {
				continue
			}
			t.SetResume(ps.AI.Cwd, ai.ResumeCommand(m.cfg.AITools, ps.AI.Tool, ps.AI.SessionID))
			g.Restored = append(g.Restored, t.Name)
		}
	}
	g.state = &state.GroupState{Group: spec.Name, Config: m.cfg.Path, Dir: m.cfg.Dir}
	return g, nil
}

func (g *Group) terminal(name string) *Terminal {
	for _, t := range g.Terminals {
		if t.Name == name {
			return t
		}
	}
	return nil
}

func (m *Manager) newAdHoc(g *Group, name, cwd string) *Terminal {
	if cwd == "" {
		cwd = g.dir
	}
	if name == "" {
		for {
			m.adhocN++
			name = "shell-" + strconv.Itoa(m.adhocN)
			if g.terminal(name) == nil {
				break
			}
		}
	}
	env := g.env.Clone()
	env.Set("ANANT_TERMINAL", name)
	t := m.wire(newTerminal(g.Name, config.Terminal{Name: name}, true, m.cfg.Shell, cwd, env, m.notify))
	g.Terminals = append(g.Terminals, t)
	return t
}

// Groups returns the running groups.
func (m *Manager) Groups() []*Group {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]*Group(nil), m.groups...)
}

// Snapshot returns the terminals of a group.
func (m *Manager) Snapshot(g *Group) []*Terminal {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]*Terminal(nil), g.Terminals...)
}

// Cwd returns the terminal's live working directory, falling back to its configured one.
func (m *Manager) Cwd(t *Terminal) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c := m.cwds[t]; c != "" {
		return c
	}
	return t.dir
}

// GlobalInit runs the global init commands.
func (m *Manager) GlobalInit(ctx context.Context, out io.Writer) error {
	env, err := m.cfg.GlobalEnv()
	if err != nil {
		return err
	}
	return hooks.Run(ctx, hooks.Spec{Label: "global init", Shell: m.cfg.Shell, Dir: m.cfg.Dir,
		Env: env.Environ(), Commands: m.cfg.Init, StopOnError: true}, out)
}

// GlobalDeinit runs the global deinit commands.
func (m *Manager) GlobalDeinit(ctx context.Context, out io.Writer) error {
	env, err := m.cfg.GlobalEnv()
	if err != nil {
		return err
	}
	return hooks.Run(ctx, hooks.Spec{Label: "global deinit", Shell: m.cfg.Shell, Dir: m.cfg.Dir,
		Env: env.Environ(), Commands: m.cfg.Deinit}, out)
}

// InitGroups runs each group's init commands, then records the groups as running.
func (m *Manager) InitGroups(ctx context.Context, out io.Writer) error {
	for _, g := range m.Groups() {
		err := hooks.Run(ctx, hooks.Spec{Label: g.Name + " init", Shell: m.cfg.Shell, Dir: g.dir,
			Env: g.env.Environ(), Commands: g.Spec.Init, StopOnError: true}, out)
		if err != nil {
			return err
		}
		g.state.PID = os.Getpid()
		g.state.StartedAt = time.Now()
		g.state.Running = true
		g.state.CleanExit = false
	}
	m.save()
	return nil
}

// StartTerminals starts every terminal.
func (m *Manager) StartTerminals() {
	for _, g := range m.Groups() {
		for _, t := range m.Snapshot(g) {
			t.Start()
		}
	}
}

// AddShell creates and starts an ad-hoc shell in a group.
func (m *Manager) AddShell(g *Group, cwd string) *Terminal {
	m.mu.Lock()
	t := m.newAdHoc(g, "", cwd)
	m.mu.Unlock()
	t.Start()
	m.save()
	return t
}

// Remove takes a terminal out of its group, then stops it and runs its deinit in the
// background. Shutdown waits for pending removals.
func (m *Manager) Remove(t *Terminal) {
	m.mu.Lock()
	for _, g := range m.groups {
		for i, x := range g.Terminals {
			if x == t {
				g.Terminals = append(g.Terminals[:i], g.Terminals[i+1:]...)
				break
			}
		}
	}
	delete(m.cwds, t)
	m.mu.Unlock()
	m.sup.mu.Lock()
	if m.sup.term == t {
		m.sup.term = nil
	}
	m.sup.mu.Unlock()
	m.save()

	m.closing.Add(1)
	go func() {
		defer m.closing.Done()
		t.Stop(context.Background(), StopTimeout, io.Discard)
		m.notify()
	}()
}

// Watch polls the process table, tracking AI sessions and live working directories,
// and persists state until ctx is cancelled.
func (m *Manager) Watch(ctx context.Context, every time.Duration) {
	go m.deliverLoop(ctx)
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		m.poll()
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (m *Manager) poll() {
	table, err := ai.Snapshot()
	if err != nil {
		return
	}
	now := time.Now()
	changed := false
	for _, g := range m.Groups() {
		for _, t := range m.Snapshot(g) {
			pid := t.pid()
			if pid == 0 {
				continue
			}
			if cwd := ai.ProcessCwd(pid); cwd != "" {
				m.mu.Lock()
				if m.cwds[t] != cwd {
					m.cwds[t] = cwd
					changed = true
				}
				m.mu.Unlock()
			}
			match := table.Find(pid, m.cfg.AITools)
			prev := t.Info().AI
			// An interactive terminal's command died but its shell lives on. AI agents
			// exiting is normal and not reported.
			if t.commandExited(len(table.Descendants(pid)) > 0) && prev == nil {
				go m.terminalExited(t, -1, false)
			}
			if match == nil {
				if prev != nil {
					t.setAI(nil)
					changed = true
				}
				continue
			}
			s := &state.AISession{Tool: match.Tool.Name, PID: match.Process.PID, Args: match.Process.Args,
				StartedAt: now, LastSeen: now, SessionID: match.SessionID}
			if prev != nil && prev.PID == s.PID {
				s.StartedAt, s.Cwd = prev.StartedAt, prev.Cwd
				if s.SessionID == "" {
					s.SessionID = prev.SessionID
				}
			} else {
				changed = true
			}
			if s.Cwd == "" {
				s.Cwd = ai.ProcessCwd(s.PID)
			}
			if s.Tool == "claude" {
				// The newest transcript wins so /clear and /resume inside Claude are followed.
				if id := ai.ClaudeSessionID(s.Cwd, s.StartedAt.Add(-30*time.Second)); id != "" {
					if prev == nil || id != prev.SessionID {
						changed = true
					}
					s.SessionID = id
				}
			}
			t.setAI(s)
		}
	}
	m.save()
	if changed {
		m.notify()
	}
}

func (m *Manager) save() {
	for _, g := range m.Groups() {
		m.mu.Lock()
		g.state.Terminals = g.state.Terminals[:0]
		for _, t := range g.Terminals {
			ts := state.TerminalState{Name: t.Name, AdHoc: t.AdHoc, Cwd: m.cwds[t], Supervisor: t.Supervisor}
			if ts.Cwd == "" {
				ts.Cwd = t.dir
			}
			ts.AI = t.Info().AI
			g.state.Terminals = append(g.state.Terminals, ts)
		}
		m.mu.Unlock()
		state.Save(g.state)
	}
}

// Shutdown stops all terminals, runs deinit hooks and records how anant exited. With
// clean=false the recorded AI sessions are resumed automatically on the next launch.
func (m *Manager) Shutdown(ctx context.Context, out io.Writer, clean bool) {
	// Persist AI sessions before stopping clears them.
	m.save()
	m.closing.Wait()
	groups := m.Groups()

	var wg sync.WaitGroup
	for _, g := range groups {
		for _, t := range m.Snapshot(g) {
			wg.Add(1)
			go func(t *Terminal) {
				defer wg.Done()
				t.Stop(ctx, StopTimeout, out)
			}(t)
		}
	}
	wg.Wait()

	for _, g := range groups {
		hooks.Run(ctx, hooks.Spec{Label: g.Name + " deinit", Shell: m.cfg.Shell, Dir: g.dir,
			Env: g.env.Environ(), Commands: g.Spec.Deinit}, out)
		g.state.Running = false
		g.state.CleanExit = clean
		state.Save(g.state)
	}
}

func descendantPIDs(root int) []int {
	table, err := ai.Snapshot()
	if err != nil {
		return nil
	}
	return table.Descendants(root)
}
