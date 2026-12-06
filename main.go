// Command anant runs and tracks named groups of terminals, resuming AI agent
// sessions when anant was closed prematurely.
package main

import (
	"context"
	"crypto/sha1"
	_ "embed"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/venkag/anant/internal/ai"
	"github.com/venkag/anant/internal/config"
	"github.com/venkag/anant/internal/session"
	"github.com/venkag/anant/internal/state"
	"github.com/venkag/anant/internal/ui"
)

// version is set at build time via -ldflags "-X main.version=...".
var version = "dev"

//go:embed anant.yaml
var exampleConfig string

const usage = `anant — multi-terminal session manager with AI session tracking

Usage:
  anant [flags] [group...]        start groups (default: autostart groups, else all)
                                  without a config file: start a session named after the
                                  current directory (or the given name) with one shell
  anant up [flags] [group...]     same as above
  anant resume [flags] <group...> resume groups, restoring recorded AI sessions
  anant list                      list configured groups and their saved sessions
  anant status [group]            show saved terminals and AI sessions
  anant delete <session...>       delete saved sessions (alias: rm); --all deletes every
                                  session that is not running
  anant init [path]               write an example anant.yaml
  anant validate -c PATH          check a configuration file
  anant ctl <command> [terminal]  control the running anant (used by the AI supervisor):
                                  list | logs <t> [--lines N] | restart <t> | stop <t> |
                                  start <t> | send <t> <text> | diagnose <t>
  anant version                   print the version

Flags:
  -c, --config PATH   config file; without it anant starts a single-shell session
  --restore-ai        always restore recorded AI sessions (default: only after a premature exit)
  --no-restore        never restore AI sessions
  --supervisor        run the AI supervisor, which diagnoses terminals that terminate
`

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "anant:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) > 0 && args[0] == "ctl" {
		return cmdCtl(args[1:])
	}
	cmd := "up"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		switch args[0] {
		case "up", "resume", "list", "ls", "status", "delete", "rm", "forget", "init", "validate", "help", "version":
			cmd, args = args[0], args[1:]
		}
	}

	fs := flag.NewFlagSet("anant", flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	var cfgPath string
	var restoreAI, noRestore, all, supervise bool
	fs.StringVar(&cfgPath, "config", "", "")
	fs.StringVar(&cfgPath, "c", "", "")
	fs.BoolVar(&restoreAI, "restore-ai", false, "")
	fs.BoolVar(&noRestore, "no-restore", false, "")
	fs.BoolVar(&all, "all", false, "")
	fs.BoolVar(&supervise, "supervisor", false, "")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	rest := fs.Args()

	switch cmd {
	case "help":
		fmt.Print(usage)
		return nil
	case "version":
		fmt.Println("anant", version)
		return nil
	case "init":
		return cmdInit(rest)
	case "delete", "rm", "forget":
		return cmdDelete(rest, all)
	}

	// A config file is used only when one is pointed to: with --config, or when resuming
	// a group whose saved session was started from one.
	if cfgPath == "" && cmd == "resume" && len(rest) > 0 {
		if st, _ := state.Load(rest[0]); st != nil && st.Config != "" {
			cfgPath = st.Config
		}
	}
	var cfg *config.Config
	var err error
	switch {
	case cfgPath != "":
		if cfg, err = config.Load(cfgPath); err != nil {
			return err
		}
	case cmd == "validate":
		return errors.New("validate: pass the config file with --config PATH")
	default:
		// No configuration: a single named session with one shell.
		if cfg, rest, err = implicitConfig(rest); err != nil {
			return err
		}
	}

	switch cmd {
	case "validate":
		fmt.Printf("%s: ok (%d groups)\n", cfg.Path, len(cfg.Groups))
		return nil
	case "list", "ls":
		if cfg.IsImplicit() {
			return cmdListSaved()
		}
		return cmdList(cfg)
	case "status":
		return cmdStatus(cfg, rest)
	}

	restore := session.RestoreAuto
	if cmd == "resume" || restoreAI {
		restore = session.RestoreAlways
	}
	if noRestore {
		restore = session.RestoreNever
	}
	if cmd == "resume" && len(rest) == 0 && !cfg.IsImplicit() {
		return errors.New("resume: name at least one group (see `anant list`)")
	}
	if supervise {
		cfg.Supervisor.Enabled = true
	}
	return cmdUp(cfg, rest, restore)
}

// cmdCtl talks to a running anant over its control socket.
func cmdCtl(args []string) error {
	fs := flag.NewFlagSet("anant ctl", flag.ContinueOnError)
	lines := fs.Int("lines", 0, "lines of output for logs")
	fs.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	// Allow flags after positional arguments: `anant ctl logs api --lines 50`.
	var pos []string
	for len(args) > 0 {
		if err := fs.Parse(args); err != nil {
			return err
		}
		if fs.NArg() == 0 {
			break
		}
		pos = append(pos, fs.Arg(0))
		args = fs.Args()[1:]
	}
	if len(pos) == 0 {
		return errors.New("ctl: missing command (list, logs, restart, stop, start, send, diagnose)")
	}
	req := session.CtlRequest{Cmd: pos[0], Lines: *lines}
	if len(pos) > 1 {
		req.Target = pos[1]
	}
	if len(pos) > 2 {
		req.Text = strings.Join(pos[2:], " ")
	}
	sock, err := session.FindSocket()
	if err != nil {
		return err
	}
	resp, err := session.Ctl(sock, req)
	if err != nil {
		return fmt.Errorf("ctl: %w", err)
	}
	if resp.Output != "" {
		fmt.Println(resp.Output)
	}
	if !resp.OK {
		return errors.New(resp.Error)
	}
	return nil
}

// implicitConfig builds the config used without a config file. The session is named after
// the current directory unless a name is given; resuming a saved session by name reuses
// the directory it was started in.
func implicitConfig(names []string) (*config.Config, []string, error) {
	if len(names) > 1 {
		return nil, nil, errors.New("without a config file only one session name can be given")
	}
	dir, err := os.Getwd()
	if err != nil {
		return nil, nil, err
	}
	var name string
	if len(names) == 1 {
		name = names[0]
		if st, _ := state.Load(name); st != nil && st.Config == "" && st.Dir != "" {
			if _, err := os.Stat(st.Dir); err == nil {
				dir = st.Dir
			}
		}
	} else {
		name = sessionName(dir)
	}
	return config.Implicit(dir, name), []string{name}, nil
}

// sessionName derives a session name from dir, disambiguating directories that share a
// base name.
func sessionName(dir string) string {
	base := strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || r == ' ' {
			return '-'
		}
		return r
	}, filepath.Base(dir))
	if base == "" || base == "." || base == "-" {
		base = "default"
	}
	if st, _ := state.Load(base); st != nil && (st.Config != "" || st.Dir != dir) {
		sum := sha1.Sum([]byte(dir))
		base += "-" + hex.EncodeToString(sum[:3])
	}
	return base
}

// cmdDelete removes saved session state. Sessions still running in another anant
// process are refused, since that process would immediately rewrite them.
func cmdDelete(names []string, all bool) error {
	if all {
		if len(names) > 0 {
			return errors.New("delete: give session names or --all, not both")
		}
		saved, err := state.List()
		if err != nil {
			return err
		}
		for _, st := range saved {
			names = append(names, st.Group)
		}
		if len(names) == 0 {
			fmt.Println("no saved sessions")
			return nil
		}
	}
	if len(names) == 0 {
		return errors.New("delete: name the sessions to delete (see `anant list`), or pass --all")
	}
	var failed bool
	for _, n := range names {
		st, err := state.Load(n)
		switch {
		case err != nil:
			fmt.Fprintf(os.Stderr, "anant: %s: %v\n", n, err)
			failed = true
			continue
		case st == nil:
			fmt.Fprintf(os.Stderr, "anant: %s: no such session\n", n)
			failed = true
			continue
		case st.Alive():
			fmt.Fprintf(os.Stderr, "anant: %s: still running (pid %d); quit it first\n", n, st.PID)
			failed = true
			continue
		}
		if err := state.Delete(n); err != nil {
			return err
		}
		fmt.Println("deleted", n)
	}
	if failed {
		return errors.New("some sessions were not deleted")
	}
	return nil
}

func cmdListSaved() error {
	saved, err := state.List()
	if err != nil {
		return err
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "SESSION\tTERMINALS\tLAST RUN\tSTATE\tAI SESSIONS\tDIR / CONFIG")
	for _, st := range saved {
		status := "stopped"
		switch {
		case st.Alive():
			status = fmt.Sprintf("running (pid %d)", st.PID)
		case st.Premature():
			status = "closed prematurely"
		}
		var names []string
		for _, t := range st.AISessions() {
			names = append(names, t.Name+":"+t.AI.Tool)
		}
		ais := strings.Join(names, ", ")
		if ais == "" {
			ais = "-"
		}
		where := st.Config
		if where == "" {
			where = st.Dir
		}
		fmt.Fprintf(w, "%s\t%d\t%s\t%s\t%s\t%s\n", st.Group, len(st.Terminals),
			st.UpdatedAt.Format("2006-01-02 15:04"), status, ais, where)
	}
	return w.Flush()
}

func defaultGroups(cfg *config.Config) []string {
	var auto, all []string
	for _, g := range cfg.Groups {
		all = append(all, g.Name)
		if g.Autostart {
			auto = append(auto, g.Name)
		}
	}
	if len(auto) > 0 {
		return auto
	}
	return all
}

func cmdUp(cfg *config.Config, names []string, restore session.RestoreMode) error {
	if len(names) == 0 {
		names = defaultGroups(cfg)
	}
	if len(names) == 0 {
		return errors.New("no groups configured")
	}

	// The UI redraws on a frame tick, so terminals need no change notification.
	mgr, err := session.NewManager(cfg, names, restore, func() {})
	if err != nil {
		return err
	}

	ctx := context.Background()
	if err := mgr.GlobalInit(ctx, os.Stdout); err != nil {
		return fmt.Errorf("global init failed: %w", err)
	}
	if err := mgr.InitGroups(ctx, os.Stdout); err != nil {
		mgr.Shutdown(ctx, os.Stdout, true)
		mgr.GlobalDeinit(ctx, os.Stdout)
		return fmt.Errorf("group init failed: %w", err)
	}

	var restored []string
	for _, g := range mgr.Groups() {
		for _, t := range g.Restored {
			restored = append(restored, g.Name+"/"+t)
		}
	}
	status := fmt.Sprintf("started %s", strings.Join(names, ", "))
	if len(restored) > 0 {
		status = "resumed AI sessions: " + strings.Join(restored, ", ")
	}

	model := ui.New(mgr, status)
	prog := tea.NewProgram(model, tea.WithAltScreen(), tea.WithMouseCellMotion())

	mgr.StartTerminals()
	watchCtx, stopWatch := context.WithCancel(ctx)
	go mgr.Watch(watchCtx, 2*time.Second)
	go mgr.Serve(watchCtx)

	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGHUP, syscall.SIGTERM, syscall.SIGINT)
	go func() {
		for s := range sigs {
			prog.Send(ui.SignalMsg{Sig: s})
		}
	}()

	_, runErr := prog.Run()
	signal.Stop(sigs)
	stopWatch()

	clean := model.Quit == ui.QuitClean && runErr == nil
	switch model.Quit {
	case ui.QuitKeepAI:
		fmt.Println("anant: stopping; AI sessions will be resumed next launch")
	case ui.QuitNone:
		fmt.Println("anant: interrupted; AI sessions will be resumed next launch")
	default:
		fmt.Println("anant: stopping terminals")
	}
	mgr.Shutdown(ctx, os.Stdout, clean)
	mgr.GlobalDeinit(ctx, os.Stdout)
	return runErr
}

func cmdInit(args []string) error {
	path := "anant.yaml"
	if len(args) > 0 {
		path = args[0]
	}
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("%s already exists", path)
	}
	if err := os.WriteFile(path, []byte(exampleConfig), 0o644); err != nil {
		return err
	}
	fmt.Println("wrote", path)
	return nil
}

func cmdList(cfg *config.Config) error {
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "GROUP\tTERMINALS\tLAST RUN\tSTATE\tAI SESSIONS")
	for _, g := range cfg.Groups {
		st, _ := state.Load(g.Name)
		last, status, ais := "-", "never run", "-"
		if st != nil {
			last = st.UpdatedAt.Format("2006-01-02 15:04")
			switch {
			case st.Alive():
				status = fmt.Sprintf("running (pid %d)", st.PID)
			case st.Premature():
				status = "closed prematurely"
			default:
				status = "stopped"
			}
			var names []string
			for _, t := range st.AISessions() {
				names = append(names, t.Name+":"+t.AI.Tool)
			}
			if len(names) > 0 {
				ais = strings.Join(names, ", ")
			}
		}
		fmt.Fprintf(w, "%s\t%d\t%s\t%s\t%s\n", g.Name, len(g.Terminals), last, status, ais)
	}
	return w.Flush()
}

func cmdStatus(cfg *config.Config, names []string) error {
	if len(names) == 0 {
		for _, g := range cfg.Groups {
			names = append(names, g.Name)
		}
	}
	for _, n := range names {
		st, err := state.Load(n)
		if err != nil {
			return err
		}
		if st == nil {
			fmt.Printf("%s: no saved session\n\n", n)
			continue
		}
		fmt.Printf("%s (updated %s, clean exit: %v)\n", n, st.UpdatedAt.Format(time.RFC822), st.CleanExit)
		for _, t := range st.Terminals {
			kind := ""
			if t.AdHoc {
				kind = " [ad-hoc]"
			}
			fmt.Printf("  %-16s %s%s\n", t.Name, t.Cwd, kind)
			if t.AI != nil {
				fmt.Printf("    ↳ %s session %q → resume with: %s\n", t.AI.Tool, t.AI.SessionID,
					ai.ResumeCommand(cfg.AITools, t.AI.Tool, t.AI.SessionID))
			}
		}
		fmt.Println()
	}
	return nil
}
