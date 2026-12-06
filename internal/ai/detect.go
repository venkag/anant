// Package ai detects AI coding agents running inside anant terminals.
package ai

import (
	"bufio"
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/venkag/anant/internal/config"
)

// Process is one row of the process table.
type Process struct {
	PID, PPID int
	Args      string
}

// Table is a snapshot of the process table indexed by parent.
type Table struct {
	byPID    map[int]Process
	children map[int][]int
}

// Snapshot reads the process table with ps(1).
func Snapshot() (*Table, error) {
	out, err := exec.Command("ps", "-axo", "pid=,ppid=,args=").Output()
	if err != nil {
		return nil, err
	}
	t := &Table{byPID: map[int]Process{}, children: map[int][]int{}}
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 3 {
			continue
		}
		pid, err1 := strconv.Atoi(f[0])
		ppid, err2 := strconv.Atoi(f[1])
		if err1 != nil || err2 != nil {
			continue
		}
		p := Process{PID: pid, PPID: ppid, Args: strings.Join(f[2:], " ")}
		t.byPID[pid] = p
		t.children[ppid] = append(t.children[ppid], pid)
	}
	return t, sc.Err()
}

// Match is an AI agent found beneath a terminal's root process.
type Match struct {
	Tool      config.AITool
	Process   Process
	Cwd       string
	SessionID string
}

var interpreters = map[string]bool{
	"node": true, "bun": true, "deno": true, "python": true, "python3": true,
	"ruby": true, "uv": true, "uvx": true, "npx": true, "pipx": true,
	// Shells running a wrapper script, e.g. `sh /usr/local/bin/claude`.
	"sh": true, "bash": true, "zsh": true, "dash": true,
}

// executable returns the effective program name of a command line, looking through
// interpreters such as `node /usr/local/bin/claude`.
func executable(args string) string {
	f := strings.Fields(args)
	if len(f) == 0 {
		return ""
	}
	name := filepath.Base(f[0])
	name = strings.TrimPrefix(name, "-") // login shells: "-zsh"
	if interpreters[name] {
		for _, a := range f[1:] {
			if strings.HasPrefix(a, "-") || a == "run" || a == "x" || a == "exec" || a == "tool" {
				continue
			}
			return strings.TrimSuffix(strings.TrimSuffix(filepath.Base(a), ".js"), ".py")
		}
	}
	return name
}

// Find returns the shallowest AI agent descending from root (breadth first), if any.
func (t *Table) Find(root int, tools []config.AITool) *Match {
	queue := append([]int(nil), t.children[root]...)
	for len(queue) > 0 {
		pid := queue[0]
		queue = queue[1:]
		p := t.byPID[pid]
		exe := executable(p.Args)
		for _, tool := range tools {
			for _, m := range tool.Match {
				if exe == m {
					return &Match{Tool: tool, Process: p, SessionID: sessionFromArgs(tool.Name, p.Args)}
				}
			}
		}
		queue = append(queue, t.children[pid]...)
	}
	return nil
}

var sessionArgRe = regexp.MustCompile(`(?:--resume|-r|--session-id|--session|resume)[ =]([A-Za-z0-9][A-Za-z0-9_.:-]{7,})`)

func sessionFromArgs(tool, args string) string {
	if m := sessionArgRe.FindStringSubmatch(args); m != nil {
		return m[1]
	}
	return ""
}

// ProcessCwd returns the working directory of a process.
func ProcessCwd(pid int) string {
	if runtime.GOOS == "linux" {
		p, _ := os.Readlink("/proc/" + strconv.Itoa(pid) + "/cwd")
		return p
	}
	out, err := exec.Command("lsof", "-a", "-p", strconv.Itoa(pid), "-d", "cwd", "-Fn").Output()
	if err != nil {
		return ""
	}
	for _, l := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(l, "n") {
			return l[1:]
		}
	}
	return ""
}

var nonAlnum = regexp.MustCompile(`[^A-Za-z0-9]`)

// ClaudeSessionID finds the most recently written Claude Code transcript for cwd.
// Claude stores transcripts at ~/.claude/projects/<cwd with non-alphanumerics as '-'>/<id>.jsonl.
func ClaudeSessionID(cwd string, since time.Time) string {
	if cwd == "" {
		return ""
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	root := os.Getenv("CLAUDE_CONFIG_DIR")
	if root == "" {
		root = filepath.Join(home, ".claude")
	}
	dir := filepath.Join(root, "projects", nonAlnum.ReplaceAllString(cwd, "-"))
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	var best string
	var bestT time.Time
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		info, err := e.Info()
		if err != nil || info.ModTime().Before(since) {
			continue
		}
		if info.ModTime().After(bestT) {
			best, bestT = strings.TrimSuffix(e.Name(), ".jsonl"), info.ModTime()
		}
	}
	return best
}

// safeSessionID matches the session ids anant will put on a command line. Ids come from
// file names and process arguments and are typed into a shell, so anything else is
// dropped in favour of the tool's "resume last" command.
var safeSessionID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}$`)

// ResumeCommand builds the command that resumes a recorded session.
func ResumeCommand(tools []config.AITool, toolName, sessionID string) string {
	if !safeSessionID.MatchString(sessionID) {
		sessionID = ""
	}
	for _, t := range tools {
		if t.Name != toolName {
			continue
		}
		if sessionID != "" && t.Resume != "" {
			return strings.ReplaceAll(t.Resume, "{session_id}", sessionID)
		}
		if t.ResumeLast != "" {
			return t.ResumeLast
		}
		return t.Name
	}
	return toolName
}

// Descendants returns every process below root, deepest last.
func (t *Table) Descendants(root int) []int {
	var out []int
	queue := append([]int(nil), t.children[root]...)
	for len(queue) > 0 {
		pid := queue[0]
		queue = queue[1:]
		out = append(out, pid)
		queue = append(queue, t.children[pid]...)
	}
	return out
}
