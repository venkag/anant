package ui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/venkag/anant/internal/config"
	"github.com/venkag/anant/internal/session"
)

func testModel(t *testing.T) *Model {
	t.Setenv("ANANT_STATE_DIR", t.TempDir())
	cfg := config.Implicit(t.TempDir(), "proj")
	cfg.Groups[0].Terminals = append(cfg.Groups[0].Terminals,
		config.Terminal{Name: "server"}, config.Terminal{Name: "agent"})
	mgr, err := session.NewManager(cfg, []string{"proj"}, session.RestoreNever, func() {})
	if err != nil {
		t.Fatal(err)
	}
	return New(mgr, "")
}

func typeKeys(m *Model, s string) {
	for _, r := range s {
		if r == ' ' {
			m.key(tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}})
		} else {
			m.key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		}
	}
}

func press(m *Model, t tea.KeyType) { m.key(tea.KeyMsg{Type: t}) }

func TestCommandBarOpensAndCancels(t *testing.T) {
	m := testModel(t)
	if m.mode != modeTerm {
		t.Fatalf("start mode = %v", m.mode)
	}
	press(m, tea.KeyCtrlUnderscore)
	if m.mode != modeCommand {
		t.Fatal("ctrl+/ did not open the command bar")
	}
	typeKeys(m, "/clo") // the leading slash is optional
	if m.cmdInput != "clo" {
		t.Errorf("input = %q", m.cmdInput)
	}
	press(m, tea.KeyEsc)
	if m.mode != modeTerm {
		t.Errorf("esc should return to terminal mode, got %v", m.mode)
	}
}

func TestCommandCompletionAndGo(t *testing.T) {
	m := testModel(t)
	press(m, tea.KeyCtrlUnderscore)
	typeKeys(m, "res")
	press(m, tea.KeyTab)
	if m.cmdInput != "restart " {
		t.Errorf("completed to %q", m.cmdInput)
	}
	m.cmdInput = "go se"
	press(m, tea.KeyTab)
	if m.cmdInput != "go server" {
		t.Errorf("arg completed to %q", m.cmdInput)
	}
	press(m, tea.KeyEnter)
	if m.selected == nil || m.selected.Name != "server" || m.mode != modeTerm {
		t.Errorf("/go server selected %v (mode %v)", m.selected, m.mode)
	}

	// Unique prefixes run; ambiguous ones explain themselves.
	m.runCommand("go ag")
	if m.selected.Name != "agent" {
		t.Errorf("/go ag selected %s", m.selected.Name)
	}
	m.runCommand("s")
	if m.status == "" || !contains(m.status, "ambiguous") {
		t.Errorf("status = %q", m.status)
	}
	m.runCommand("bogus")
	if !contains(m.status, "unknown command") {
		t.Errorf("status = %q", m.status)
	}
}

func TestCommandHistoryAndPassthrough(t *testing.T) {
	m := testModel(t)
	press(m, tea.KeyCtrlUnderscore)
	typeKeys(m, "next")
	press(m, tea.KeyEnter)
	if m.selected.Name != "server" {
		t.Errorf("/next selected %s", m.selected.Name)
	}
	press(m, tea.KeyCtrlUnderscore)
	press(m, tea.KeyUp)
	if m.cmdInput != "next" {
		t.Errorf("history recall = %q", m.cmdInput)
	}
	m.cmdInput = ""
	// ctrl+/ twice closes the bar (and would send 0x1F to a running terminal).
	press(m, tea.KeyCtrlUnderscore)
	if m.mode != modeTerm {
		t.Errorf("double ctrl+/ should close the bar, mode %v", m.mode)
	}
}

func contains(s, sub string) bool { return strings.Contains(s, sub) }
