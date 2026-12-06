// Package hooks runs init / deinit command lists.
package hooks

import (
	"context"
	"fmt"
	"io"
	"os/exec"
	"time"
)

// Spec describes where and how to run a list of commands.
type Spec struct {
	Label    string
	Shell    string
	Dir      string
	Env      []string
	Commands []string
	// StopOnError aborts the remaining commands after the first failure.
	StopOnError bool
	// Timeout per command; zero means no timeout.
	Timeout time.Duration
}

// Run executes each command with `shell -c`, streaming output to out.
func Run(ctx context.Context, s Spec, out io.Writer) error {
	var firstErr error
	for _, c := range s.Commands {
		fmt.Fprintf(out, "\x1b[2m[anant] %s: $ %s\x1b[0m\n", s.Label, c)
		cctx, cancel := ctx, context.CancelFunc(func() {})
		if s.Timeout > 0 {
			cctx, cancel = context.WithTimeout(ctx, s.Timeout)
		}
		cmd := exec.CommandContext(cctx, s.Shell, "-c", c)
		cmd.Dir = s.Dir
		cmd.Env = s.Env
		cmd.Stdout = out
		cmd.Stderr = out
		err := cmd.Run()
		cancel()
		if err != nil {
			err = fmt.Errorf("%s: %q: %w", s.Label, c, err)
			fmt.Fprintf(out, "\x1b[31m[anant] %v\x1b[0m\n", err)
			if firstErr == nil {
				firstErr = err
			}
			if s.StopOnError {
				return err
			}
		}
	}
	return firstErr
}
