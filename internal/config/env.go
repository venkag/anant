package config

import (
	"bufio"
	"fmt"
	"os"
	"sort"
	"strings"
)

// Env is an ordered set of environment overrides layered on top of the process environment.
type Env struct {
	vars map[string]string
}

// NewEnv returns an empty overlay.
func NewEnv() *Env { return &Env{vars: map[string]string{}} }

// Clone copies the overlay.
func (e *Env) Clone() *Env {
	n := NewEnv()
	for k, v := range e.vars {
		n.vars[k] = v
	}
	return n
}

// Set sets a variable.
func (e *Env) Set(k, v string) { e.vars[k] = v }

// Lookup resolves a variable from the overlay, falling back to the process environment.
func (e *Env) Lookup(k string) (string, bool) {
	if v, ok := e.vars[k]; ok {
		return v, true
	}
	return os.LookupEnv(k)
}

// Expand substitutes $VAR and ${VAR} using the overlay and process env.
func (e *Env) Expand(s string) string {
	return os.Expand(s, func(k string) string {
		v, _ := e.Lookup(k)
		return v
	})
}

// Layer applies env files (in order) then inline variables. Values may reference
// variables from earlier layers with $VAR / ${VAR}. A file name ending in "?" (or
// starting with it) is optional and skipped when missing.
func (e *Env) Layer(baseDir string, files []string, inline map[string]string) error {
	for _, f := range files {
		optional := strings.HasPrefix(f, "?") || strings.HasSuffix(f, "?")
		path := ResolvePath(baseDir, strings.TrimSuffix(strings.TrimPrefix(f, "?"), "?"))
		if err := e.loadFile(path); err != nil {
			if optional && os.IsNotExist(err) {
				continue
			}
			return fmt.Errorf("env file %s: %w", path, err)
		}
	}
	// Sorted for deterministic expansion between inline keys.
	keys := make([]string, 0, len(inline))
	for k := range inline {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		e.vars[k] = e.Expand(inline[k])
	}
	return nil
}

// Environ returns os.Environ() with the overlay applied, suitable for exec.Cmd.Env.
func (e *Env) Environ() []string {
	out := make([]string, 0, len(e.vars)+64)
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if _, overridden := e.vars[k]; !overridden {
			out = append(out, kv)
		}
	}
	keys := make([]string, 0, len(e.vars))
	for k := range e.vars {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		out = append(out, k+"="+e.vars[k])
	}
	return out
}

// Overrides returns a copy of the overlay variables.
func (e *Env) Overrides() map[string]string {
	m := make(map[string]string, len(e.vars))
	for k, v := range e.vars {
		m[k] = v
	}
	return m
}

// loadFile parses a dotenv file: KEY=VALUE lines, optional `export ` prefix,
// # comments, single quotes (literal) and double quotes (escapes + expansion).
func (e *Env) loadFile(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	lineNo := 0
	for sc.Scan() {
		lineNo++
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			return fmt.Errorf("line %d: expected KEY=VALUE", lineNo)
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		switch {
		case len(v) >= 2 && v[0] == '\'' && v[len(v)-1] == '\'':
			v = v[1 : len(v)-1]
		case len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"':
			v = strings.NewReplacer(`\n`, "\n", `\t`, "\t", `\"`, `"`, `\\`, `\`).Replace(v[1 : len(v)-1])
			v = e.Expand(v)
		default:
			if i := strings.Index(v, " #"); i >= 0 {
				v = strings.TrimSpace(v[:i])
			}
			v = e.Expand(v)
		}
		e.vars[k] = v
	}
	return sc.Err()
}

// GlobalEnv builds the global environment layer.
func (c *Config) GlobalEnv() (*Env, error) {
	e := NewEnv()
	e.Set("ANANT", "1")
	if c.Path != "" {
		e.Set("ANANT_CONFIG", c.Path)
	}
	if err := e.Layer(c.Dir, c.EnvFiles, c.Env); err != nil {
		return nil, err
	}
	return e, nil
}

// GroupEnv builds global + group layers.
func (c *Config) GroupEnv(g *Group) (*Env, error) {
	e, err := c.GlobalEnv()
	if err != nil {
		return nil, err
	}
	e.Set("ANANT_GROUP", g.Name)
	if err := e.Layer(c.GroupDir(g), g.EnvFiles, g.Env); err != nil {
		return nil, fmt.Errorf("group %q: %w", g.Name, err)
	}
	return e, nil
}

// TerminalEnv builds global + group + terminal layers.
func (c *Config) TerminalEnv(g *Group, t *Terminal) (*Env, error) {
	e, err := c.GroupEnv(g)
	if err != nil {
		return nil, err
	}
	e.Set("ANANT_TERMINAL", t.Name)
	if err := e.Layer(c.TerminalDir(g, t), t.EnvFiles, t.Env); err != nil {
		return nil, fmt.Errorf("group %q terminal %q: %w", g.Name, t.Name, err)
	}
	return e, nil
}
