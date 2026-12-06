package ui

import (
	tea "github.com/charmbracelet/bubbletea"
)

// keyBytes translates a key press into the byte sequence a terminal would send.
func keyBytes(k tea.KeyMsg, appCursor bool) []byte {
	var out []byte
	if k.Alt {
		out = append(out, 0x1b)
	}
	switch {
	case k.Type == tea.KeyRunes:
		return append(out, []byte(string(k.Runes))...)
	case k.Type == tea.KeySpace:
		return append(out, ' ')
	case k.Type >= 0 && k.Type <= 31, k.Type == 127:
		// Control characters (ctrl+a…, enter, tab, esc, backspace) map to themselves.
		return append(out, byte(k.Type))
	}
	csi := func(final string) []byte {
		if appCursor {
			return append(out, []byte("\x1bO"+final)...)
		}
		return append(out, []byte("\x1b["+final)...)
	}
	seq := map[tea.KeyType]string{
		tea.KeyShiftTab: "\x1b[Z",
		tea.KeyHome:     "\x1b[H", tea.KeyEnd: "\x1b[F",
		tea.KeyPgUp: "\x1b[5~", tea.KeyPgDown: "\x1b[6~",
		tea.KeyDelete: "\x1b[3~", tea.KeyInsert: "\x1b[2~",
		tea.KeyCtrlUp: "\x1b[1;5A", tea.KeyCtrlDown: "\x1b[1;5B", tea.KeyCtrlRight: "\x1b[1;5C", tea.KeyCtrlLeft: "\x1b[1;5D",
		tea.KeyShiftUp: "\x1b[1;2A", tea.KeyShiftDown: "\x1b[1;2B", tea.KeyShiftRight: "\x1b[1;2C", tea.KeyShiftLeft: "\x1b[1;2D",
		tea.KeyCtrlHome: "\x1b[1;5H", tea.KeyCtrlEnd: "\x1b[1;5F",
		tea.KeyF1: "\x1bOP", tea.KeyF2: "\x1bOQ", tea.KeyF3: "\x1bOR", tea.KeyF4: "\x1bOS",
		tea.KeyF5: "\x1b[15~", tea.KeyF6: "\x1b[17~", tea.KeyF7: "\x1b[18~", tea.KeyF8: "\x1b[19~",
		tea.KeyF9: "\x1b[20~", tea.KeyF10: "\x1b[21~", tea.KeyF11: "\x1b[23~", tea.KeyF12: "\x1b[24~",
	}
	switch k.Type {
	case tea.KeyUp:
		return csi("A")
	case tea.KeyDown:
		return csi("B")
	case tea.KeyRight:
		return csi("C")
	case tea.KeyLeft:
		return csi("D")
	}
	if s, ok := seq[k.Type]; ok {
		return append(out, []byte(s)...)
	}
	return nil
}
