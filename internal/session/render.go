package session

import (
	"strconv"
	"strings"

	"github.com/venkag/anant/internal/vt10x"
)

// vt10x glyph mode bits (unexported upstream).
const (
	attrReverse   = 1 << 0
	attrUnderline = 1 << 1
	attrBold      = 1 << 2
	attrItalic    = 1 << 4
	attrBlink     = 1 << 5
)

// Selection is a linear (reading-order) range of cells, inclusive of both ends.
type Selection struct {
	StartX, StartY, EndX, EndY int
}

// Normalized orders the selection so Start precedes End.
func (s Selection) Normalized() Selection {
	if s.EndY < s.StartY || (s.EndY == s.StartY && s.EndX < s.StartX) {
		return Selection{s.EndX, s.EndY, s.StartX, s.StartY}
	}
	return s
}

// Contains reports whether cell (x, y) is inside a normalized selection.
func (s Selection) Contains(x, y int) bool {
	if y < s.StartY || y > s.EndY {
		return false
	}
	if y == s.StartY && x < s.StartX {
		return false
	}
	if y == s.EndY && x > s.EndX {
		return false
	}
	return true
}

// viewCell returns the glyph at (x, y) of the view scrolled offset lines back into
// history. Call with vt locked.
func viewCell(vt vt10x.Terminal, offset, x, y int) vt10x.Glyph {
	h := vt.HistoryLen()
	offset = min(offset, h)
	if idx := h - offset + y; idx < h {
		return vt.HistoryCell(x, idx)
	} else {
		return vt.Cell(x, idx-h)
	}
}

// SelectedText returns the text inside sel, trimming trailing blanks on each line.
func (t *Terminal) SelectedText(sel Selection) string {
	t.mu.Lock()
	vt, offset := t.vt, t.scroll
	t.mu.Unlock()
	sel = sel.Normalized()
	vt.Lock()
	defer vt.Unlock()
	cols, rows := vt.Size()
	var lines []string
	for y := max(sel.StartY, 0); y <= min(sel.EndY, rows-1); y++ {
		var b strings.Builder
		for x := 0; x < cols; x++ {
			if !sel.Contains(x, y) {
				continue
			}
			c := viewCell(vt, offset, x, y).Char
			if c == 0 || c < ' ' {
				c = ' '
			}
			b.WriteRune(c)
		}
		lines = append(lines, strings.TrimRight(b.String(), " "))
	}
	return strings.Join(lines, "\n")
}

// Render returns the visible screen as ANSI-styled lines of exactly cols×rows cells,
// scrolled back into history by the terminal's scroll offset. Cells inside sel (if
// non-nil) are shown reversed.
func (t *Terminal) Render(showCursor bool, sel *Selection) string {
	t.mu.Lock()
	vt, offset := t.vt, t.scroll
	t.mu.Unlock()

	vt.Lock()
	defer vt.Unlock()
	cols, rows := vt.Size()
	cur := vt.Cursor()
	cursorOn := showCursor && offset == 0 && vt.CursorVisible()
	var norm Selection
	if sel != nil {
		norm = sel.Normalized()
	}

	var b strings.Builder
	b.Grow(cols * rows * 2)
	for y := 0; y < rows; y++ {
		var last string
		for x := 0; x < cols; x++ {
			g := viewCell(vt, offset, x, y)
			invert := cursorOn && x == cur.X && y == cur.Y
			if sel != nil && norm.Contains(x, y) {
				invert = !invert
			}
			sgr := sgrFor(g, invert)
			if sgr != last {
				b.WriteString("\x1b[0")
				b.WriteString(sgr)
				b.WriteByte('m')
				last = sgr
			}
			c := g.Char
			if c == 0 || c < ' ' {
				c = ' '
			}
			b.WriteRune(c)
		}
		b.WriteString("\x1b[0m")
		if y < rows-1 {
			b.WriteByte('\n')
		}
	}
	return b.String()
}

func sgrFor(g vt10x.Glyph, cursor bool) string {
	fg, bg := g.FG, g.BG
	reverse := g.Mode&attrReverse != 0
	if reverse {
		// vt10x already swapped colours; undo and let the host terminal reverse.
		fg, bg = bg, fg
	}
	if cursor {
		reverse = !reverse
	}
	var b strings.Builder
	if g.Mode&attrBold != 0 {
		b.WriteString(";1")
	}
	if g.Mode&attrItalic != 0 {
		b.WriteString(";3")
	}
	if g.Mode&attrUnderline != 0 {
		b.WriteString(";4")
	}
	if g.Mode&attrBlink != 0 {
		b.WriteString(";5")
	}
	if reverse {
		b.WriteString(";7")
	}
	writeColor(&b, fg, false)
	writeColor(&b, bg, true)
	return b.String()
}

func writeColor(b *strings.Builder, c vt10x.Color, bg bool) {
	switch {
	case c == vt10x.DefaultFG || c == vt10x.DefaultBG || c == vt10x.DefaultCursor:
		return
	case c < 8:
		base := 30
		if bg {
			base = 40
		}
		b.WriteString(";" + strconv.Itoa(base+int(c)))
	case c < 16:
		base := 90
		if bg {
			base = 100
		}
		b.WriteString(";" + strconv.Itoa(base+int(c)-8))
	case c < 256:
		if bg {
			b.WriteString(";48;5;")
		} else {
			b.WriteString(";38;5;")
		}
		b.WriteString(strconv.Itoa(int(c)))
	case c < 1<<24:
		if bg {
			b.WriteString(";48;2;")
		} else {
			b.WriteString(";38;2;")
		}
		b.WriteString(strconv.Itoa(int(c>>16&0xff)) + ";" + strconv.Itoa(int(c>>8&0xff)) + ";" + strconv.Itoa(int(c&0xff)))
	}
}

// AppCursor reports whether the application requested application cursor keys.
func (t *Terminal) AppCursor() bool { return t.mode()&vt10x.ModeAppCursor != 0 }

// AltScreen reports whether a full-screen application is using the alternate screen.
func (t *Terminal) AltScreen() bool { return t.mode()&vt10x.ModeAltScreen != 0 }

// MouseReporting reports whether the application asked for mouse events, and whether
// it wants them SGR-encoded.
func (t *Terminal) MouseReporting() (on, sgr bool) {
	m := t.mode()
	return m&vt10x.ModeMouseMask != 0, m&vt10x.ModeMouseSgr != 0
}

func (t *Terminal) mode() vt10x.ModeFlag {
	t.mu.Lock()
	vt := t.vt
	t.mu.Unlock()
	return vt.Mode()
}

// ScrollBy moves the view n lines back into history (negative n moves forward).
// It returns the new offset.
func (t *Terminal) ScrollBy(n int) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.vt.Lock()
	h := t.vt.HistoryLen()
	t.vt.Unlock()
	t.scroll = max(0, min(t.scroll+n, h))
	return t.scroll
}

// ScrollToBottom returns the view to the live screen.
func (t *Terminal) ScrollToBottom() {
	t.mu.Lock()
	t.scroll = 0
	t.mu.Unlock()
}

// Scroll returns the current scroll offset and the history length.
func (t *Terminal) Scroll() (offset, history int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.vt.Lock()
	defer t.vt.Unlock()
	return t.scroll, t.vt.HistoryLen()
}
