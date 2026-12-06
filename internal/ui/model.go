// Package ui is anant's terminal user interface.
package ui

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/venkag/anant/internal/clipboard"
	"github.com/venkag/anant/internal/session"
)

const (
	sidebarWidth = 32
	frameRate    = 33 * time.Millisecond
	// PrefixKey returns focus from a terminal to the sidebar.
	PrefixKey = "ctrl+g"
)

// QuitMode is how the user left anant.
type QuitMode int

const (
	// QuitNone: still running / killed by a signal (treated as premature).
	QuitNone QuitMode = iota
	// QuitClean stops everything; AI sessions are not resumed next time.
	QuitClean
	// QuitKeepAI stops everything but resumes AI sessions on the next launch.
	QuitKeepAI
)

type mode int

const (
	modeNav mode = iota
	modeTerm
	modeCommand // the ctrl+/ command bar is open
)

type tickMsg struct{}

// SignalMsg asks the UI to exit because the process received a signal.
type SignalMsg struct{ Sig os.Signal }

type row struct {
	term  *session.Terminal
	group *session.Group
}

// action is something the user can trigger by key or by clicking a button.
type action int

const (
	actNone action = iota
	actNew
	actRestart
	actStop
	actStart
	actClose
	actCopyDir
	actCopyScreen
	actQuit
	actQuitKeepAI
	actScrollBottom
	actDiagnose
	actSupervisor
)

// wheelLines is how far one wheel notch scrolls the scrollback.
const wheelLines = 3

// hit is the screen region of a clickable button, recorded while rendering.
type hit struct {
	y, x0, x1 int
	act       action
	group     *session.Group
}

// Model is the bubbletea model.
type Model struct {
	mgr *session.Manager

	width, height int
	mode          mode
	selected      *session.Terminal
	rows          []row // sidebar rows, index = screen line
	status        string
	statusAt      time.Time

	// Mouse selection inside the terminal pane (pane-relative cells).
	sel       *session.Selection
	selecting bool

	hits []hit // clickable regions from the last render

	// Command bar (ctrl+/).
	prevMode   mode
	cmdInput   string
	cmdHistory []string
	histPos    int

	Quit QuitMode
}

// New creates the UI model; initialStatus is flashed in the footer.
func New(mgr *session.Manager, initialStatus string) *Model {
	m := &Model{mgr: mgr, status: initialStatus, statusAt: time.Now()}
	for _, g := range mgr.Groups() {
		if ts := mgr.Snapshot(g); len(ts) > 0 {
			m.selected = ts[0]
			m.mode = modeTerm
			break
		}
	}
	return m
}

func tick() tea.Cmd { return tea.Tick(frameRate, func(time.Time) tea.Msg { return tickMsg{} }) }

// Init implements tea.Model.
func (m *Model) Init() tea.Cmd { return tick() }

func (m *Model) paneSize() (int, int) {
	return max(m.width-sidebarWidth-1, 10), max(m.height-2, 3)
}

func (m *Model) flash(format string, a ...any) {
	m.status = fmt.Sprintf(format, a...)
	m.statusAt = time.Now()
}

// Update implements tea.Model.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tickMsg:
		for {
			select {
			case s := <-m.mgr.Messages():
				m.flash("%s", s)
				continue
			default:
			}
			break
		}
		return m, tick()
	case SignalMsg:
		m.Quit = QuitNone
		return m, tea.Quit
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.resizeAll()
		return m, nil
	case tea.MouseMsg:
		return m.mouse(msg)
	case tea.KeyMsg:
		return m.key(msg)
	}
	return m, nil
}

func (m *Model) resizeAll() {
	cols, rows := m.paneSize()
	for _, g := range m.mgr.Groups() {
		for _, t := range m.mgr.Snapshot(g) {
			t.Resize(cols, rows)
		}
	}
}

func (m *Model) key(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	m.sel = nil
	if m.mode == modeCommand {
		return m, m.commandKey(k)
	}
	if k.String() == CommandKey {
		m.openCommandBar()
		return m, nil
	}
	switch m.mode {
	case modeTerm:
		if k.String() == PrefixKey {
			m.mode = modeNav
			return m, nil
		}
		t := m.selected
		if t == nil {
			return m, nil
		}
		if t.Info().Status != session.StatusRunning {
			// The process has exited: enter dismisses the terminal, r brings it back.
			switch k.String() {
			case "enter":
				m.do(actClose, nil)
			case "r":
				m.do(actStart, nil)
			}
			return m, nil
		}
		if b := keyBytes(k, t.AppCursor()); b != nil {
			t.ScrollToBottom()
			t.Write(b)
		}
		return m, nil
	}

	// Navigation mode.
	switch k.String() {
	case "j", "down":
		m.move(1)
	case "k", "up":
		m.move(-1)
	case "J", "shift+down":
		m.moveGroup(1)
	case "K", "shift+up":
		m.moveGroup(-1)
	case "enter", "i", "tab", "l", "right", PrefixKey:
		if m.selected != nil {
			m.mode = modeTerm
		}
	case "r":
		return m, m.do(actRestart, nil)
	case "s":
		return m, m.do(actStop, nil)
	case "S":
		return m, m.do(actStart, nil)
	case "n":
		return m, m.do(actNew, nil)
	case "x":
		return m, m.do(actClose, nil)
	case "c":
		return m, m.do(actCopyDir, nil)
	case "y":
		return m, m.do(actCopyScreen, nil)
	case "q", "ctrl+q":
		return m, m.do(actQuit, nil)
	case "Q":
		return m, m.do(actQuitKeepAI, nil)
	case "pgup", "pgdown":
		if t := m.selected; t != nil {
			_, rows := m.paneSize()
			if k.String() == "pgup" {
				t.ScrollBy(rows - 1)
			} else {
				t.ScrollBy(-(rows - 1))
			}
		}
	case "G", "end":
		return m, m.do(actScrollBottom, nil)
	}
	return m, nil
}

// do performs an action on the selected terminal (or group g, for actNew).
func (m *Model) do(a action, g *session.Group) tea.Cmd {
	t := m.selected
	switch a {
	case actNew:
		if g == nil {
			g = m.currentGroup()
		}
		if g == nil {
			return nil
		}
		cwd := ""
		if t != nil && m.currentGroup() == g {
			cwd = m.mgr.Cwd(t)
		}
		nt := m.mgr.AddShell(g, cwd)
		cols, rows := m.paneSize()
		nt.Resize(cols, rows)
		m.selected = nt
		m.mode = modeTerm
	case actRestart:
		if t != nil {
			go func() {
				t.Stop(context.Background(), session.StopTimeout, nil)
				t.Start()
			}()
			m.flash("restarting %s/%s", t.Group, t.Name)
		}
	case actStop:
		if t != nil {
			go t.Stop(context.Background(), session.StopTimeout, nil)
			m.flash("stopping %s/%s", t.Group, t.Name)
		}
	case actStart:
		if t != nil {
			go t.Start()
		}
	case actClose:
		if t != nil {
			m.closeTerminal(t)
		}
	case actCopyDir:
		m.copyDir()
	case actCopyScreen:
		if t != nil {
			cols, rows := m.paneSize()
			m.copyText(t.SelectedText(session.Selection{EndX: cols - 1, EndY: rows - 1}), "screen")
		}
	case actQuit:
		m.Quit = QuitClean
		return tea.Quit
	case actQuitKeepAI:
		m.Quit = QuitKeepAI
		return tea.Quit
	case actDiagnose:
		if t != nil && !t.Supervisor {
			m.mgr.Diagnose(t)
		}
	case actSupervisor:
		if sup := m.mgr.StartSupervisor(); sup != nil {
			cols, rows := m.paneSize()
			sup.Resize(cols, rows)
			m.selected = sup
			m.mode = modeTerm
		}
	case actScrollBottom:
		if t != nil {
			t.ScrollToBottom()
		}
	}
	return nil
}

// closeTerminal stops (running deinit) and removes t, selecting a neighbour.
func (m *Model) closeTerminal(t *session.Terminal) {
	all := m.flat()
	var next *session.Terminal
	for i, x := range all {
		if x != t {
			continue
		}
		if i+1 < len(all) {
			next = all[i+1]
		} else if i > 0 {
			next = all[i-1]
		}
	}
	m.mgr.Remove(t)
	m.selected = next
	m.sel = nil
	if next == nil {
		m.mode = modeNav
		m.flash("all terminals closed · click + new on a group, or quit")
	} else {
		m.flash("closed %s/%s", t.Group, t.Name)
	}
}

func (m *Model) copyText(text, what string) {
	var osc io.Writer
	if os.Getenv("SSH_TTY") != "" || os.Getenv("SSH_CONNECTION") != "" {
		osc = os.Stdout
	}
	if err := clipboard.Copy(text, osc); err != nil {
		m.flash("copy failed: %v", err)
		return
	}
	n := len([]rune(text))
	m.flash("copied %s (%d chars)", what, n)
}

func (m *Model) copyDir() {
	if m.selected == nil {
		return
	}
	dir := m.mgr.Cwd(m.selected)
	if err := clipboard.Copy(dir, nil); err != nil {
		m.flash("copy failed: %v", err)
		return
	}
	m.flash("copied directory %s", dir)
}

func (m *Model) mouse(e tea.MouseMsg) (tea.Model, tea.Cmd) {
	paneX := sidebarWidth + 1
	cols, rows := m.paneSize()

	if e.Action == tea.MouseActionPress && e.Button == tea.MouseButtonLeft {
		for _, h := range m.hits {
			if e.Y == h.y && e.X >= h.x0 && e.X < h.x1 {
				m.sel = nil
				return m, m.do(h.act, h.group)
			}
		}
	}

	// Sidebar clicks select a terminal.
	if e.X < sidebarWidth {
		if e.Action == tea.MouseActionPress && e.Button == tea.MouseButtonLeft && e.Y < len(m.rows) {
			r := m.rows[e.Y]
			if r.term != nil {
				m.selected = r.term
				m.mode = modeTerm
				m.sel = nil
			}
		}
		return m, nil
	}

	// Header and footer rows hold only buttons.
	if e.Y == 0 || e.Y > rows {
		return m, nil
	}

	if m.selected == nil {
		return m, nil
	}
	x := min(max(e.X-paneX, 0), cols-1)
	y := min(max(e.Y-1, 0), rows-1)
	switch {
	case e.Action == tea.MouseActionPress && e.Button == tea.MouseButtonLeft:
		m.sel = &session.Selection{StartX: x, StartY: y, EndX: x, EndY: y}
		m.selecting = true
		m.mode = modeTerm
	case e.Action == tea.MouseActionMotion && m.selecting && m.sel != nil:
		m.sel.EndX, m.sel.EndY = x, y
	case e.Action == tea.MouseActionRelease && m.selecting:
		m.selecting = false
		if m.sel != nil {
			m.sel.EndX, m.sel.EndY = x, y
			if *m.sel == (session.Selection{StartX: m.sel.StartX, StartY: m.sel.StartY, EndX: m.sel.StartX, EndY: m.sel.StartY}) {
				m.sel = nil // plain click, nothing selected
			} else if text := m.selected.SelectedText(*m.sel); text != "" {
				m.copyText(text, "selection")
			}
		}
	case e.Action == tea.MouseActionPress && (e.Button == tea.MouseButtonWheelUp || e.Button == tea.MouseButtonWheelDown):
		m.wheel(m.selected, e.Button == tea.MouseButtonWheelUp, x, y)
	}
	return m, nil
}

// wheel handles a mouse-wheel notch over the terminal pane at cell (x, y), the way a
// regular terminal emulator would.
func (m *Model) wheel(t *session.Terminal, up bool, x, y int) {
	offset, _ := t.Scroll()
	if offset == 0 {
		if on, sgr := t.MouseReporting(); on {
			// The application handles the mouse itself: send it a wheel event.
			btn := 65
			if up {
				btn = 64
			}
			if sgr {
				t.Write([]byte(fmt.Sprintf("\x1b[<%d;%d;%dM", btn, x+1, y+1)))
			} else {
				t.Write([]byte{0x1b, '[', 'M', byte(32 + btn), byte(min(32+x+1, 255)), byte(min(32+y+1, 255))})
			}
			return
		}
		if t.AltScreen() {
			// Full-screen apps without mouse support (less, man, …) get arrow keys.
			k := tea.KeyMsg{Type: tea.KeyDown}
			if up {
				k.Type = tea.KeyUp
			}
			for i := 0; i < wheelLines; i++ {
				t.Write(keyBytes(k, t.AppCursor()))
			}
			return
		}
	}
	m.sel = nil
	if up {
		t.ScrollBy(wheelLines)
	} else {
		t.ScrollBy(-wheelLines)
	}
}

func (m *Model) flat() []*session.Terminal {
	var out []*session.Terminal
	for _, g := range m.mgr.Groups() {
		out = append(out, m.mgr.Snapshot(g)...)
	}
	return out
}

func (m *Model) move(d int) {
	all := m.flat()
	if len(all) == 0 {
		m.selected = nil
		return
	}
	idx := 0
	for i, t := range all {
		if t == m.selected {
			idx = i
		}
	}
	idx = (idx + d + len(all)) % len(all)
	m.selected = all[idx]
}

func (m *Model) moveGroup(d int) {
	groups := m.mgr.Groups()
	gi := 0
	for i, g := range groups {
		if g == m.currentGroup() {
			gi = i
		}
	}
	for n := 0; n < len(groups); n++ {
		gi = (gi + d + len(groups)) % len(groups)
		if ts := m.mgr.Snapshot(groups[gi]); len(ts) > 0 {
			m.selected = ts[0]
			return
		}
	}
}

func (m *Model) currentGroup() *session.Group {
	groups := m.mgr.Groups()
	for _, g := range groups {
		for _, t := range m.mgr.Snapshot(g) {
			if t == m.selected {
				return g
			}
		}
	}
	if len(groups) > 0 {
		return groups[0]
	}
	return nil
}

// ---- rendering ----

var (
	cAccent  = lipgloss.Color("#a78bfa")
	cDim     = lipgloss.Color("#6b7280")
	cGreen   = lipgloss.Color("#34d399")
	cYellow  = lipgloss.Color("#fbbf24")
	cRed     = lipgloss.Color("#f87171")
	cMagenta = lipgloss.Color("#f472b6")
	cBlue    = lipgloss.Color("#60a5fa")

	sTitle    = lipgloss.NewStyle().Bold(true).Foreground(cAccent)
	sGroup    = lipgloss.NewStyle().Bold(true)
	sDim      = lipgloss.NewStyle().Foreground(cDim)
	sSection  = lipgloss.NewStyle().Foreground(cDim).Bold(true)
	sSelected = lipgloss.NewStyle().Background(lipgloss.Color("#374151"))
	sBorder   = lipgloss.NewStyle().Foreground(lipgloss.Color("#374151"))
	sHeader   = lipgloss.NewStyle().Bold(true)
	sDir      = lipgloss.NewStyle().Foreground(cBlue).Underline(true)
	sMode     = lipgloss.NewStyle().Bold(true).Padding(0, 1)
	sButton   = lipgloss.NewStyle().Background(lipgloss.Color("#374151")).Foreground(lipgloss.Color("#e5e7eb"))
	sDanger   = sButton.Foreground(cRed)
	sPrimary  = sButton.Foreground(cGreen)
)

// button renders label as a clickable button at screen position (x, y).
func (m *Model) button(label string, st lipgloss.Style, a action, g *session.Group, x, y int) string {
	out := st.Render(" " + label + " ")
	m.hits = append(m.hits, hit{y: y, x0: x, x1: x + lipgloss.Width(out), act: a, group: g})
	return out
}

// buttons lays out buttons left to right from x, separated by a space.
func (m *Model) buttons(x, y int, specs ...buttonSpec) string {
	var b strings.Builder
	for i, sp := range specs {
		if i > 0 {
			b.WriteByte(' ')
			x++
		}
		s := m.button(sp.label, sp.style, sp.act, sp.group, x, y)
		x += lipgloss.Width(s)
		b.WriteString(s)
	}
	return b.String()
}

type buttonSpec struct {
	label string
	style lipgloss.Style
	act   action
	group *session.Group
}

func buttonsWidth(specs ...buttonSpec) int {
	w := 0
	for i, sp := range specs {
		if i > 0 {
			w++
		}
		w += lipgloss.Width(sp.label) + 2
	}
	return w
}

func icon(i session.Info) (string, lipgloss.Color) {
	switch {
	case i.AI != nil && i.Busy:
		return "◆", cMagenta
	case i.AI != nil:
		return "◇", cMagenta
	case i.Status == session.StatusRunning && i.Busy:
		return "●", cYellow
	case i.Status == session.StatusRunning:
		return "●", cGreen
	case i.Status == session.StatusExited && i.ExitCode != 0, i.Status == session.StatusFailed:
		return "✕", cRed
	case i.Status == session.StatusStopped:
		return "■", cDim
	case i.Status == session.StatusExited:
		return "○", cDim
	}
	return "…", cDim
}

func activity(i session.Info) string {
	switch {
	case i.Status == session.StatusExited:
		return fmt.Sprintf("exit %d", i.ExitCode)
	case i.Status != session.StatusRunning:
		return i.Status.String()
	case i.AI != nil && i.Busy:
		return "working"
	case i.AI != nil:
		return "waiting"
	case i.Busy:
		return "busy"
	}
	return "idle"
}

func fit(s string, w int) string {
	s = ansi.Truncate(s, w, "…")
	if pad := w - lipgloss.Width(s); pad > 0 {
		s += strings.Repeat(" ", pad)
	}
	return s
}

func (m *Model) sidebar(h int) []string {
	var lines []string
	m.rows = m.rows[:0]
	add := func(s string, r row) {
		lines = append(lines, fit(s, sidebarWidth))
		m.rows = append(m.rows, r)
	}
	add(" "+sTitle.Render("anant")+sDim.Render(" · sessions"), row{})
	add("", row{})

	type aiRow struct {
		t    *session.Terminal
		info session.Info
	}
	var ais []aiRow
	var groupRows []int
	for _, g := range m.mgr.Groups() {
		add(" "+sGroup.Render("▾ "+g.Name), row{group: g})
		groupRows = append(groupRows, len(lines)-1)
		for _, t := range m.mgr.Snapshot(g) {
			info := t.Info()
			ic, col := icon(info)
			name := t.Name
			if t.Supervisor {
				ic, col = "◎", cBlue
			} else if t.AdHoc {
				name += sDim.Render(" +")
			}
			right := activity(info)
			if info.AI != nil {
				right = info.AI.Tool + " " + right
				ais = append(ais, aiRow{t, info})
			}
			left := "   " + lipgloss.NewStyle().Foreground(col).Render(ic) + " " + name
			gap := sidebarWidth - lipgloss.Width(left) - lipgloss.Width(right) - 1
			line := left + strings.Repeat(" ", max(gap, 1)) + sDim.Render(right)
			line = fit(line, sidebarWidth)
			if t == m.selected {
				line = sSelected.Render(ansi.Strip(line))
			}
			lines = append(lines, line)
			m.rows = append(m.rows, row{term: t, group: g})
		}
	}

	add("", row{})
	add(" "+sSection.Render("AI SESSIONS"), row{})
	if len(ais) == 0 {
		add("   "+sDim.Render("none detected"), row{})
	}
	for _, a := range ais {
		add("   "+lipgloss.NewStyle().Foreground(cMagenta).Render("◆ ")+a.t.Group+"/"+a.t.Name, row{term: a.t})
		detail := a.info.AI.Tool + " · " + activity(a.info)
		if id := a.info.AI.SessionID; id != "" {
			detail += " · " + id[:min(8, len(id))]
		}
		add("     "+sDim.Render(detail), row{term: a.t})
	}

	const footerRows = 2
	for len(lines) < h-footerRows {
		add("", row{})
	}
	lines = lines[:min(len(lines), max(h-footerRows, 0))]
	m.rows = m.rows[:len(lines)]

	// A "+" on each visible group header adds a shell to that group.
	plus := buttonSpec{label: "+ new", style: sPrimary, act: actNew}
	for _, y := range groupRows {
		if y >= len(lines) {
			continue
		}
		plus.group = m.rows[y].group
		x := sidebarWidth - buttonsWidth(plus) - 1
		lines[y] = fit(strings.TrimRight(lines[y], " "), x) + m.buttons(x, y, plus) + " "
	}

	y := len(lines)
	bar := []string{
		" " + m.buttons(1, y, buttonSpec{"⧉ copy screen", sButton, actCopyScreen, nil}, buttonSpec{"quit anant", sDanger, actQuit, nil}),
		sDim.Render(" ctrl+/ commands · " + PrefixKey + " sidebar"),
	}
	for _, l := range bar {
		if len(lines) < h {
			lines = append(lines, fit(l, sidebarWidth))
		}
	}
	return lines
}

func prettyPath(p string) string {
	if home, err := os.UserHomeDir(); err == nil && (p == home || strings.HasPrefix(p, home+string(filepath.Separator))) {
		return "~" + p[len(home):]
	}
	return p
}

func (m *Model) header(w int) string {
	if m.selected == nil {
		return fit(sDim.Render(" no terminal selected"), w)
	}
	t := m.selected
	info := t.Info()
	paneX := sidebarWidth + 1

	var specs []buttonSpec
	if info.Status == session.StatusRunning {
		specs = append(specs, buttonSpec{"↻ restart", sButton, actRestart, nil}, buttonSpec{"■ stop", sButton, actStop, nil})
	} else {
		if !t.Supervisor {
			specs = append(specs, buttonSpec{"◎ diagnose", sPrimary, actDiagnose, nil})
		}
		specs = append(specs, buttonSpec{"▶ start", sPrimary, actStart, nil})
	}
	specs = append(specs, buttonSpec{"✕ close", sDanger, actClose, nil})

	ic, col := icon(info)
	status := lipgloss.NewStyle().Foreground(col).Render(ic) + " " + activity(info)
	if info.AI != nil {
		status = lipgloss.NewStyle().Foreground(cMagenta).Render(info.AI.Tool) + " " + status
	}
	status += "  "
	if offset, hist := t.Scroll(); offset > 0 {
		specs = append([]buttonSpec{{"⤓ latest", sPrimary, actScrollBottom, nil}}, specs...)
		status = lipgloss.NewStyle().Foreground(cYellow).Render(fmt.Sprintf("↑ %d/%d", offset, hist)) + "  " + status
	}
	bx := w - buttonsWidth(specs...) - 1
	right := status + m.buttons(paneX+bx, 0, specs...) + " "

	// The directory label is itself a button that copies the path.
	name := " " + sHeader.Render(t.Group) + sDim.Render(" › ") + sHeader.Render(t.Name) + "  "
	room := w - lipgloss.Width(right) - lipgloss.Width(name) - 1
	dir := "⌂ " + prettyPath(m.mgr.Cwd(t)) + " ⧉"
	if lipgloss.Width(dir) > room {
		dir = ansi.TruncateLeft(dir, lipgloss.Width(dir)-max(room, 4)+1, "…")
	}
	left := name + sDir.Render(dir)
	m.hits = append(m.hits, hit{y: 0, x0: paneX + lipgloss.Width(name), x1: paneX + lipgloss.Width(left), act: actCopyDir})
	return fit(left, w-lipgloss.Width(right)) + right
}

func (m *Model) footer(w int) string {
	if m.mode == modeCommand {
		return m.commandBar(w)
	}
	var md string
	switch m.mode {
	case modeTerm:
		md = sMode.Background(cGreen).Foreground(lipgloss.Color("#111827")).Render("TERMINAL")
	default:
		md = sMode.Background(cAccent).Foreground(lipgloss.Color("#111827")).Render("SIDEBAR")
	}
	msg := ""
	switch {
	case m.status != "" && time.Since(m.statusAt) < 6*time.Second:
		msg = m.status
	case m.mode == modeTerm:
		msg = sDim.Render("ctrl+/ commands · keys go to the terminal · wheel scrolls · drag to select & copy")
	default:
		msg = sDim.Render("ctrl+/ commands · j/k move · enter focus · n new · x close · c copy dir · q quit · Q quit, resume AI next launch")
	}
	return fit(md+" "+msg, w)
}

// View implements tea.Model.
func (m *Model) View() string {
	if m.width == 0 {
		return "starting anant…"
	}
	cols, rows := m.paneSize()
	m.hits = m.hits[:0]
	side := m.sidebar(m.height)

	pane := make([]string, 0, rows+2)
	pane = append(pane, m.header(cols))
	if m.selected != nil {
		showCursor := m.mode == modeTerm || (m.mode == modeCommand && m.prevMode == modeTerm)
		body := strings.Split(m.selected.Render(showCursor, m.sel), "\n")
		for i := 0; i < rows; i++ {
			if i < len(body) {
				pane = append(pane, fit(body[i], cols))
			} else {
				pane = append(pane, strings.Repeat(" ", cols))
			}
		}
	} else {
		for i := 0; i < rows; i++ {
			pane = append(pane, strings.Repeat(" ", cols))
		}
	}
	pane = append(pane, m.footer(cols))

	var b strings.Builder
	border := sBorder.Render("│")
	for i := 0; i < m.height; i++ {
		s := strings.Repeat(" ", sidebarWidth)
		if i < len(side) {
			s = side[i]
		}
		p := ""
		if i < len(pane) {
			p = pane[i]
		}
		b.WriteString(s + border + p)
		if i < m.height-1 {
			b.WriteByte('\n')
		}
	}
	return b.String()
}
