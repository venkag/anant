// Package clipboard copies text to the system clipboard.
package clipboard

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"runtime"
	"strings"
)

var tools = [][]string{
	{"pbcopy"},
	{"wl-copy"},
	{"xclip", "-selection", "clipboard"},
	{"xsel", "--clipboard", "--input"},
	{"clip.exe"},
}

// Copy places text on the clipboard using a native tool when available, and always
// also emits an OSC 52 sequence to osc (the controlling terminal) so copying works
// over SSH. osc may be nil.
func Copy(text string, osc io.Writer) error {
	if osc != nil {
		fmt.Fprintf(osc, "\x1b]52;c;%s\a", base64.StdEncoding.EncodeToString([]byte(text)))
	}
	for _, t := range tools {
		if t[0] == "pbcopy" && runtime.GOOS != "darwin" {
			continue
		}
		if _, err := exec.LookPath(t[0]); err != nil {
			continue
		}
		cmd := exec.Command(t[0], t[1:]...)
		cmd.Stdin = strings.NewReader(text)
		return cmd.Run()
	}
	if osc != nil {
		return nil
	}
	return errors.New("no clipboard tool found (install pbcopy, wl-copy, xclip or xsel)")
}
