// Package state persists group sessions so they can be resumed after anant exits,
// including AI agent sessions that were running when anant was closed prematurely.
package state

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// AISession is an AI agent that was running inside a terminal.
type AISession struct {
	Tool      string    `json:"tool"`
	SessionID string    `json:"session_id,omitempty"`
	Cwd       string    `json:"cwd"`
	Args      string    `json:"args"`
	PID       int       `json:"pid"`
	StartedAt time.Time `json:"started_at"`
	LastSeen  time.Time `json:"last_seen"`
}

// TerminalState is the persisted state of one terminal.
type TerminalState struct {
	Name string `json:"name"`
	// AdHoc terminals were created at runtime rather than from the config.
	AdHoc bool       `json:"adhoc,omitempty"`
	Cwd   string     `json:"cwd,omitempty"`
	AI    *AISession `json:"ai,omitempty"`
	// Supervisor marks the AI session that diagnoses terminated terminals.
	Supervisor bool `json:"supervisor,omitempty"`
}

// GroupState is the persisted state of one group session.
type GroupState struct {
	Group  string `json:"group"`
	Config string `json:"config,omitempty"`
	// Dir is the base directory; for sessions started without a config it identifies
	// the session and is reused when resuming it from elsewhere.
	Dir       string          `json:"dir,omitempty"`
	PID       int             `json:"pid"`
	StartedAt time.Time       `json:"started_at"`
	UpdatedAt time.Time       `json:"updated_at"`
	Running   bool            `json:"running"`
	CleanExit bool            `json:"clean_exit"`
	Terminals []TerminalState `json:"terminals"`
}

// AISessions returns terminals that had a live AI session.
func (g *GroupState) AISessions() []TerminalState {
	var out []TerminalState
	for _, t := range g.Terminals {
		if t.AI != nil {
			out = append(out, t)
		}
	}
	return out
}

// Terminal finds a terminal by name.
func (g *GroupState) Terminal(name string) *TerminalState {
	for i := range g.Terminals {
		if g.Terminals[i].Name == name {
			return &g.Terminals[i]
		}
	}
	return nil
}

// Premature reports whether the previous run ended without a clean shutdown: either it
// recorded an unclean exit, or it claims to be running but its process is gone.
func (g *GroupState) Premature() bool {
	if g.CleanExit {
		return false
	}
	if g.Running && processAlive(g.PID) && g.PID != os.Getpid() {
		return false // still running elsewhere
	}
	return true
}

// Alive reports whether another anant process currently owns this group.
func (g *GroupState) Alive() bool {
	return g.Running && !g.CleanExit && g.PID != os.Getpid() && processAlive(g.PID)
}

// Dir returns the state directory ($ANANT_STATE_DIR or ~/.local/state/anant).
func Dir() (string, error) {
	if d := os.Getenv("ANANT_STATE_DIR"); d != "" {
		return d, os.MkdirAll(d, 0o700)
	}
	base := os.Getenv("XDG_STATE_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(home, ".local", "state")
	}
	d := filepath.Join(base, "anant", "sessions")
	migrateLegacy(filepath.Join(base, "varga"), filepath.Join(base, "anant"))
	return d, os.MkdirAll(d, 0o700)
}

// migrateLegacy moves state saved under the tool's previous name ("varga") into place,
// once, if nothing exists at the new location yet.
func migrateLegacy(old, cur string) {
	if _, err := os.Stat(cur); err == nil {
		return
	}
	if _, err := os.Stat(old); err == nil {
		os.Rename(old, cur)
	}
}

func path(group string) (string, error) {
	d, err := Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, group+".json"), nil
}

// Load reads a group's state. A missing file returns (nil, nil).
func Load(group string) (*GroupState, error) {
	p, err := path(group)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var g GroupState
	if err := json.Unmarshal(data, &g); err != nil {
		return nil, err
	}
	return &g, nil
}

// Save atomically writes a group's state.
func Save(g *GroupState) error {
	p, err := path(g.Group)
	if err != nil {
		return err
	}
	g.UpdatedAt = time.Now()
	data, err := json.MarshalIndent(g, "", "  ")
	if err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// Delete removes a group's saved state.
func Delete(group string) error {
	p, err := path(group)
	if err != nil {
		return err
	}
	err = os.Remove(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// List returns every saved group state, most recently updated first.
func List() ([]*GroupState, error) {
	d, err := Dir()
	if err != nil {
		return nil, err
	}
	matches, _ := filepath.Glob(filepath.Join(d, "*.json"))
	var out []*GroupState
	for _, m := range matches {
		name := filepath.Base(m)
		g, err := Load(name[:len(name)-len(".json")])
		if err == nil && g != nil {
			out = append(out, g)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	return out, nil
}
