// Package config loads and validates anant workspace configuration.
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Config is the top-level anant configuration file.
type Config struct {
	// Shell used for interactive terminals and hook commands. Defaults to $SHELL.
	Shell string `yaml:"shell"`

	// Global environment, applied to every hook and terminal.
	Env      map[string]string `yaml:"env"`
	EnvFiles []string          `yaml:"env_files"`

	// Global hooks: run once when anant starts / exits.
	Init   []string `yaml:"init"`
	Deinit []string `yaml:"deinit"`

	// AI tool detection and resume rules. Merged over the built-in defaults by name.
	AITools []AITool `yaml:"ai_tools"`

	Groups []Group `yaml:"groups"`

	// Supervisor is an AI session that is told when terminals terminate.
	Supervisor Supervisor `yaml:"supervisor"`

	// Path of the file this config was loaded from; empty for an implicit config.
	Path string `yaml:"-"`
	// Directory relative paths (cwd, env_files) are resolved against.
	Dir string `yaml:"-"`
}

// Group is a named set of terminals that are started, stopped and resumed together.
type Group struct {
	Name        string            `yaml:"name"`
	Description string            `yaml:"description"`
	Cwd         string            `yaml:"cwd"`
	Env         map[string]string `yaml:"env"`
	EnvFiles    []string          `yaml:"env_files"`
	Init        []string          `yaml:"init"`
	Deinit      []string          `yaml:"deinit"`
	// Autostart groups are launched when anant is run without naming a group.
	Autostart bool       `yaml:"autostart"`
	Terminals []Terminal `yaml:"terminals"`
}

// Terminal is a single pty-backed terminal inside a group.
type Terminal struct {
	Name     string            `yaml:"name"`
	Cwd      string            `yaml:"cwd"`
	Env      map[string]string `yaml:"env"`
	EnvFiles []string          `yaml:"env_files"`
	// Init commands are typed into the terminal's shell before Command.
	Init []string `yaml:"init"`
	// Deinit commands run (outside the pty) after the terminal is stopped.
	Deinit []string `yaml:"deinit"`
	// Command is the long-running process. Empty means a plain interactive shell.
	Command string `yaml:"command"`
	// Restart the command when it exits: "never" (default), "on-failure", "always".
	Restart string `yaml:"restart"`
	// Interactive (default true) runs the command inside an interactive shell, so the
	// shell remains when the command exits. When false the command is exec'd directly.
	Interactive *bool `yaml:"interactive"`
}

// AITool describes how to recognise an AI coding agent and how to resume it.
type AITool struct {
	Name string `yaml:"name"`
	// Match lists executable names (basename of argv[0] or of a script argument).
	Match []string `yaml:"match"`
	// Resume is used when a session id is known; {session_id} is substituted.
	Resume string `yaml:"resume"`
	// ResumeLast is used when no session id is known (e.g. "claude --continue").
	ResumeLast string `yaml:"resume_last"`
}

// Supervisor configures the AI session that diagnoses terminals whose process
// terminated. It only ever receives the final output of a terminated process.
type Supervisor struct {
	Enabled bool `yaml:"enabled"`
	// Command starts the agent; anant appends a briefing as its initial prompt.
	Command string `yaml:"command"`
	// Instructions are appended to the briefing (project-specific guidance).
	Instructions string `yaml:"instructions"`
	// OnExit selects which terminations are reported: "failure" (default: non-zero or
	// unknown exit code), "any", or "never" (only manual /diagnose).
	OnExit string `yaml:"on_exit"`
	// Watch limits reporting to these terminals ("name" or "group/name"); empty = all.
	Watch []string `yaml:"watch"`
	// TailLines is how much of the terminated process's final output is included.
	TailLines int `yaml:"tail_lines"`
	// Cooldown is the minimum time between reports for the same terminal (e.g. a
	// crash-looping service with restart: always).
	Cooldown string `yaml:"cooldown"`
}

// CooldownDuration parses Cooldown (validated by Validate).
func (s Supervisor) CooldownDuration() time.Duration {
	d, _ := time.ParseDuration(s.Cooldown)
	return d
}

// IsInteractive reports whether the terminal runs inside an interactive shell.
func (t Terminal) IsInteractive() bool { return t.Interactive == nil || *t.Interactive }

// DefaultAITools are recognised without any configuration.
var DefaultAITools = []AITool{
	{Name: "claude", Match: []string{"claude"}, Resume: "claude --resume {session_id}", ResumeLast: "claude --continue"},
	{Name: "codex", Match: []string{"codex"}, Resume: "codex resume {session_id}", ResumeLast: "codex resume --last"},
	{Name: "gemini", Match: []string{"gemini"}, ResumeLast: "gemini --resume latest"},
	{Name: "opencode", Match: []string{"opencode"}, ResumeLast: "opencode --continue"},
	{Name: "aider", Match: []string{"aider"}, ResumeLast: "aider --restore-chat-history"},
	{Name: "cursor-agent", Match: []string{"cursor-agent"}, Resume: "cursor-agent --resume {session_id}", ResumeLast: "cursor-agent resume"},
	{Name: "amp", Match: []string{"amp"}, ResumeLast: "amp threads continue"},
	{Name: "goose", Match: []string{"goose"}, ResumeLast: "goose session --resume"},
}

// Implicit is the configuration used when no config file is given: a single group named
// name with one interactive shell in dir. Further terminals are added at runtime.
func Implicit(dir, name string) *Config {
	c := &Config{
		Dir:    dir,
		Groups: []Group{{Name: name, Terminals: []Terminal{{Name: "shell"}}}},
	}
	c.applyDefaults()
	return c
}

// IsImplicit reports whether c was not loaded from a file.
func (c *Config) IsImplicit() bool { return c.Path == "" }

// Load reads, defaults and validates a config file.
func Load(path string) (*Config, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return nil, err
	}
	var c Config
	dec := yaml.NewDecoder(strings.NewReader(string(data)))
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("parse %s: %w", abs, err)
	}
	c.Path = abs
	c.Dir = filepath.Dir(abs)
	c.applyDefaults()
	if err := c.Validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", abs, err)
	}
	return &c, nil
}

func (c *Config) applyDefaults() {
	if c.Shell == "" {
		c.Shell = os.Getenv("SHELL")
	}
	if c.Shell == "" {
		c.Shell = "/bin/sh"
	}
	c.AITools = mergeAITools(DefaultAITools, c.AITools)
	sv := &c.Supervisor
	if sv.Command == "" {
		sv.Command = "claude"
	}
	if sv.OnExit == "" {
		sv.OnExit = "failure"
	}
	if sv.TailLines <= 0 {
		sv.TailLines = 80
	}
	if sv.Cooldown == "" {
		sv.Cooldown = "30s"
	}
}

func mergeAITools(defaults, overrides []AITool) []AITool {
	out := append([]AITool(nil), defaults...)
	for _, o := range overrides {
		if len(o.Match) == 0 {
			o.Match = []string{o.Name}
		}
		replaced := false
		for i := range out {
			if out[i].Name == o.Name {
				out[i] = o
				replaced = true
			}
		}
		if !replaced {
			out = append(out, o)
		}
	}
	return out
}

// Validate checks names are present and unique.
func (c *Config) Validate() error {
	switch c.Supervisor.OnExit {
	case "", "failure", "any", "never":
	default:
		return fmt.Errorf("supervisor.on_exit must be failure, any or never")
	}
	if c.Supervisor.Cooldown != "" {
		if _, err := time.ParseDuration(c.Supervisor.Cooldown); err != nil {
			return fmt.Errorf("supervisor.cooldown: %w", err)
		}
	}
	seen := map[string]bool{}
	for gi, g := range c.Groups {
		if g.Name == "" {
			return fmt.Errorf("groups[%d]: name is required", gi)
		}
		if strings.ContainsAny(g.Name, "/\\") {
			return fmt.Errorf("group %q: name must not contain path separators", g.Name)
		}
		if seen[g.Name] {
			return fmt.Errorf("group %q: duplicate name", g.Name)
		}
		seen[g.Name] = true
		tseen := map[string]bool{}
		for ti, t := range g.Terminals {
			if t.Name == "" {
				return fmt.Errorf("group %q terminals[%d]: name is required", g.Name, ti)
			}
			if tseen[t.Name] {
				return fmt.Errorf("group %q terminal %q: duplicate name", g.Name, t.Name)
			}
			tseen[t.Name] = true
			switch t.Restart {
			case "", "never", "on-failure", "always":
			default:
				return fmt.Errorf("group %q terminal %q: restart must be never, on-failure or always", g.Name, t.Name)
			}
			if !t.IsInteractive() && t.Command == "" {
				return fmt.Errorf("group %q terminal %q: interactive: false requires a command", g.Name, t.Name)
			}
		}
	}
	return nil
}

// Group returns the group with the given name.
func (c *Config) Group(name string) (*Group, bool) {
	for i := range c.Groups {
		if c.Groups[i].Name == name {
			return &c.Groups[i], true
		}
	}
	return nil, false
}

// ResolvePath resolves p relative to base, expanding ~ and environment variables.
func ResolvePath(base, p string) string {
	if p == "" {
		return base
	}
	p = os.ExpandEnv(p)
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			p = filepath.Join(home, strings.TrimPrefix(p, "~"))
		}
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(base, p)
	}
	return filepath.Clean(p)
}

// GroupDir is the working directory of a group.
func (c *Config) GroupDir(g *Group) string { return ResolvePath(c.Dir, g.Cwd) }

// TerminalDir is the working directory of a terminal.
func (c *Config) TerminalDir(g *Group, t *Terminal) string {
	return ResolvePath(c.GroupDir(g), t.Cwd)
}
