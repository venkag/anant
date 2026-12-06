package ui

import (
	"fmt"
	"sort"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/venkag/anant/internal/session"
)

// CommandKey opens the command bar. Terminals send ctrl+/ as 0x1F, which bubbletea
// reports as ctrl+_ (the same byte). Pressing it twice sends a literal 0x1F to the
// terminal, for readline's undo.
const CommandKey = "ctrl+_"

// command is a /command typed into the command bar.
type command struct {
	name string
	args string // argument placeholder shown in hints, e.g. "<terminal>"
	help string
	run  func(m *Model, args []string) tea.Cmd
	// complete lists candidates for the command's first argument.
	complete func(m *Model) []string
}

var commands []command

func init() {
	act := func(a action) func(*Model, []string) tea.Cmd {
		return func(m *Model, _ []string) tea.Cmd { return m.do(a, nil) }
	}
	commands = []command{
		{name: "new", args: "[group]", help: "open a new shell", run: cmdNew, complete: (*Model).groupNames},
		{name: "close", help: "close the terminal (runs its deinit)", run: act(actClose)},
		{name: "restart", help: "restart the terminal", run: act(actRestart)},
		{name: "stop", help: "stop the terminal (runs its deinit)", run: act(actStop)},
		{name: "start", help: "start a stopped terminal", run: act(actStart)},
		{name: "go", args: "<terminal>", help: "switch to a terminal", run: cmdGo, complete: (*Model).terminalNames},
		{name: "next", help: "switch to the next terminal", run: func(m *Model, _ []string) tea.Cmd { m.move(1); return nil }},
		{name: "prev", help: "switch to the previous terminal", run: func(m *Model, _ []string) tea.Cmd { m.move(-1); return nil }},
		{name: "supervisor", help: "start / show the AI supervisor", run: act(actSupervisor)},
		{name: "diagnose", help: "send this terminal's output to the supervisor", run: act(actDiagnose)},
		{name: "copy", help: "copy the visible screen", run: act(actCopyScreen)},
		{name: "copydir", help: "copy the working directory", run: act(actCopyDir)},
		{name: "latest", help: "scroll back to the live screen", run: act(actScrollBottom)},
		{name: "sidebar", help: "switch to the keyboard sidebar", run: func(m *Model, _ []string) tea.Cmd { m.mode = modeNav; return nil }},
		{name: "quit", help: "stop everything and quit", run: act(actQuit)},
		{name: "quit-keep-ai", help: "quit; resume AI sessions next launch", run: act(actQuitKeepAI)},
		{name: "help", help: "list commands", run: cmdHelp},
	}
}

// matchCommands returns commands whose name starts with prefix; an exact match wins.
func matchCommands(prefix string) []command {
	var out []command
	for _, c := range commands {
		if c.name == prefix {
			return []command{c}
		}
		if strings.HasPrefix(c.name, prefix) {
			out = append(out, c)
		}
	}
	return out
}

func (m *Model) openCommandBar() {
	if m.mode != modeCommand {
		m.prevMode = m.mode
	}
	m.mode = modeCommand
	m.cmdInput = ""
	m.histPos = len(m.cmdHistory)
}

func (m *Model) closeCommandBar() {
	m.mode = m.prevMode
	if m.selected == nil {
		m.mode = modeNav
	}
}

// commandKey handles a key while the command bar is open. Nothing reaches the terminal.
func (m *Model) commandKey(k tea.KeyMsg) tea.Cmd {
	switch k.String() {
	case "esc", "ctrl+c":
		m.closeCommandBar()
	case CommandKey:
		// Pressed twice: pass the key through to the terminal.
		m.closeCommandBar()
		if m.cmdInput == "" && m.mode == modeTerm && m.selected != nil {
			m.selected.Write([]byte{0x1f})
		}
	case "enter":
		line := strings.TrimSpace(m.cmdInput)
		m.closeCommandBar()
		if line == "" {
			return nil
		}
		if n := len(m.cmdHistory); n == 0 || m.cmdHistory[n-1] != line {
			m.cmdHistory = append(m.cmdHistory, line)
		}
		return m.runCommand(line)
	case "tab":
		m.completeCommand()
	case "backspace":
		if m.cmdInput == "" {
			m.closeCommandBar()
			return nil
		}
		r := []rune(m.cmdInput)
		m.cmdInput = string(r[:len(r)-1])
	case "ctrl+u":
		m.cmdInput = ""
	case "up":
		if m.histPos > 0 {
			m.histPos--
			m.cmdInput = m.cmdHistory[m.histPos]
		}
	case "down":
		if m.histPos < len(m.cmdHistory) {
			m.histPos++
			m.cmdInput = ""
			if m.histPos < len(m.cmdHistory) {
				m.cmdInput = m.cmdHistory[m.histPos]
			}
		}
	default:
		if k.Type == tea.KeyRunes || k.Type == tea.KeySpace {
			in := m.cmdInput + string(k.Runes)
			if k.Type == tea.KeySpace {
				in = m.cmdInput + " "
			}
			// Typing the leading "/" is optional.
			m.cmdInput = strings.TrimPrefix(in, "/")
		}
	}
	return nil
}

func (m *Model) runCommand(line string) tea.Cmd {
	fields := strings.Fields(strings.TrimPrefix(line, "/"))
	if len(fields) == 0 {
		return nil
	}
	matches := matchCommands(fields[0])
	switch len(matches) {
	case 0:
		m.flash("unknown command /%s · /help lists commands", fields[0])
		return nil
	case 1:
		return matches[0].run(m, fields[1:])
	}
	var names []string
	for _, c := range matches {
		names = append(names, "/"+c.name)
	}
	m.flash("/%s is ambiguous: %s", fields[0], strings.Join(names, " "))
	return nil
}

// completeCommand completes the command name, or its first argument.
func (m *Model) completeCommand() {
	name, arg, hasArg := strings.Cut(m.cmdInput, " ")
	if !hasArg {
		var names []string
		for _, c := range matchCommands(name) {
			names = append(names, c.name)
		}
		if p := commonPrefix(names); len(p) > len(name) {
			m.cmdInput = p
		}
		if len(names) == 1 {
			m.cmdInput = names[0] + " "
		}
		return
	}
	cs := matchCommands(name)
	if len(cs) != 1 || cs[0].complete == nil {
		return
	}
	var cands []string
	for _, c := range cs[0].complete(m) {
		if strings.HasPrefix(c, arg) {
			cands = append(cands, c)
		}
	}
	if p := commonPrefix(cands); len(p) > len(arg) {
		m.cmdInput = cs[0].name + " " + p
	}
}

func commonPrefix(ss []string) string {
	if len(ss) == 0 {
		return ""
	}
	p := ss[0]
	for _, s := range ss[1:] {
		for !strings.HasPrefix(s, p) {
			p = p[:len(p)-1]
		}
	}
	return p
}

func (m *Model) groupNames() []string {
	var out []string
	for _, g := range m.mgr.Groups() {
		out = append(out, g.Name)
	}
	return out
}

// terminalNames lists terminals as bare names, plus group/name when there are several groups.
func (m *Model) terminalNames() []string {
	groups := m.mgr.Groups()
	var out []string
	for _, g := range groups {
		for _, t := range m.mgr.Snapshot(g) {
			out = append(out, t.Name)
			if len(groups) > 1 {
				out = append(out, g.Name+"/"+t.Name)
			}
		}
	}
	sort.Strings(out)
	return out
}

func cmdNew(m *Model, args []string) tea.Cmd {
	if len(args) == 0 {
		return m.do(actNew, nil)
	}
	for _, g := range m.mgr.Groups() {
		if g.Name == args[0] {
			return m.do(actNew, g)
		}
	}
	m.flash("no group %q", args[0])
	return nil
}

// cmdGo switches to a terminal by name, group/name, or unique prefix of either.
func cmdGo(m *Model, args []string) tea.Cmd {
	if len(args) == 0 {
		m.flash("usage: /go <terminal>")
		return nil
	}
	want := args[0]
	var exact, prefix []*session.Terminal
	for _, g := range m.mgr.Groups() {
		for _, t := range m.mgr.Snapshot(g) {
			for _, n := range []string{t.Name, g.Name + "/" + t.Name} {
				if n == want {
					exact = append(exact, t)
					break
				} else if strings.HasPrefix(n, want) {
					prefix = append(prefix, t)
					break
				}
			}
		}
	}
	found := exact
	if len(found) == 0 {
		found = prefix
	}
	switch len(found) {
	case 0:
		m.flash("no terminal %q", want)
	case 1:
		m.selected = found[0]
		m.mode = modeTerm
	default:
		m.flash("%q matches %d terminals; use group/name", want, len(found))
	}
	return nil
}

func cmdHelp(m *Model, _ []string) tea.Cmd {
	var names []string
	for _, c := range commands {
		names = append(names, "/"+c.name)
	}
	m.flash("commands: %s · tab completes", strings.Join(names, " "))
	return nil
}

// commandBar renders the footer while the command bar is open: the input plus hints
// for the commands that match it.
func (m *Model) commandBar(w int) string {
	md := sMode.Background(cYellow).Foreground(lipgloss.Color("#111827")).Render("COMMAND")
	input := "/" + m.cmdInput + lipgloss.NewStyle().Reverse(true).Render(" ")
	name, _, hasArg := strings.Cut(m.cmdInput, " ")
	matches := matchCommands(name)
	var hint string
	switch {
	case len(matches) == 1:
		c := matches[0]
		hint = fmt.Sprintf("/%s %s — %s", c.name, c.args, c.help)
		if hasArg && c.complete != nil {
			hint += " · " + strings.Join(c.complete(m), " ")
		}
	case len(matches) == 0:
		hint = "no such command · esc to cancel"
	default:
		var names []string
		for _, c := range matches {
			names = append(names, c.name)
		}
		hint = strings.Join(names, " ") + " · tab completes · esc cancels"
	}
	return fit(md+" "+input+"  "+sDim.Render(hint), w)
}
