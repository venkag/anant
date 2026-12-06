package vt10x

import (
	"fmt"
	"strings"
	"testing"
)

func historyLine(t *State, y int) string {
	var b strings.Builder
	for x := 0; x < 20; x++ {
		b.WriteRune(t.HistoryCell(x, y).Char)
	}
	return strings.TrimRight(b.String(), " \x00")
}

func TestHistoryCapturesScrolledLines(t *testing.T) {
	vt := New(WithSize(20, 5))
	for i := 0; i < 12; i++ {
		fmt.Fprintf(vt, "line %d\r\n", i)
	}
	st := vt.(*terminal).State
	st.Lock()
	defer st.Unlock()
	// 12 lines + empty prompt line on a 5-row screen: 8 lines scrolled off.
	if n := st.HistoryLen(); n != 8 {
		t.Fatalf("history len = %d, want 8", n)
	}
	if got := historyLine(st, 0); got != "line 0" {
		t.Errorf("oldest = %q", got)
	}
	if got := historyLine(st, 7); got != "line 7" {
		t.Errorf("newest = %q", got)
	}
}

func TestHistoryIgnoresAltScreenAndCaps(t *testing.T) {
	vt := New(WithSize(20, 3))
	st := vt.(*terminal).State
	st.maxHistory = 10
	fmt.Fprint(vt, "\x1b[?1049h") // alternate screen
	for i := 0; i < 10; i++ {
		fmt.Fprintf(vt, "alt %d\r\n", i)
	}
	fmt.Fprint(vt, "\x1b[?1049l")
	st.Lock()
	if n := st.HistoryLen(); n != 0 {
		t.Errorf("alt screen leaked %d lines into history", n)
	}
	st.Unlock()
	for i := 0; i < 50; i++ {
		fmt.Fprintf(vt, "main %d\r\n", i)
	}
	st.Lock()
	defer st.Unlock()
	if n := st.HistoryLen(); n != 10 {
		t.Errorf("history len = %d, want cap 10", n)
	}
	if got := historyLine(st, 9); got != "main 47" {
		t.Errorf("newest = %q", got)
	}
}
