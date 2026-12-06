package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// CtlRequest is a `anant ctl` command sent over the control socket.
type CtlRequest struct {
	Cmd    string `json:"cmd"`
	Target string `json:"target,omitempty"`
	Lines  int    `json:"lines,omitempty"`
	Text   string `json:"text,omitempty"`
}

// CtlResponse is the reply to a CtlRequest.
type CtlResponse struct {
	OK     bool   `json:"ok"`
	Output string `json:"output,omitempty"`
	Error  string `json:"error,omitempty"`
}

// SocketDir holds the control sockets of running anant processes. It is short (under
// $TMPDIR) because unix socket paths are limited to ~104 bytes.
func SocketDir() string {
	return filepath.Join(os.TempDir(), "anant-"+strconv.Itoa(os.Getuid()))
}

// SocketPath is the control socket of the anant process pid.
func SocketPath(pid int) string { return filepath.Join(SocketDir(), strconv.Itoa(pid)+".sock") }

// Socket is this manager's control socket path (exported to terminals as ANANT_SOCKET).
func (m *Manager) Socket() string { return m.socket }

// Serve answers control requests until ctx is cancelled, then removes the socket.
func (m *Manager) Serve(ctx context.Context) error {
	if err := privateDir(SocketDir()); err != nil {
		return err
	}
	os.Remove(m.socket)
	l, err := net.Listen("unix", m.socket)
	if err != nil {
		return err
	}
	os.Chmod(m.socket, 0o600)
	go func() {
		<-ctx.Done()
		l.Close()
		os.Remove(m.socket)
	}()
	for {
		c, err := l.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		go m.serveConn(c)
	}
}

func (m *Manager) serveConn(c net.Conn) {
	defer c.Close()
	c.SetDeadline(time.Now().Add(time.Minute))
	var req CtlRequest
	if err := json.NewDecoder(c).Decode(&req); err != nil {
		json.NewEncoder(c).Encode(CtlResponse{Error: err.Error()})
		return
	}
	out, err := m.handle(req)
	resp := CtlResponse{OK: err == nil, Output: out}
	if err != nil {
		resp.Error = err.Error()
	}
	json.NewEncoder(c).Encode(resp)
}

func (m *Manager) handle(req CtlRequest) (string, error) {
	if req.Cmd == "list" {
		return m.listTerminals(), nil
	}
	if req.Target == "" {
		return "", fmt.Errorf("%s: name a terminal (see `anant ctl list`)", req.Cmd)
	}
	t, err := m.Resolve(req.Target)
	if err != nil {
		return "", err
	}
	switch req.Cmd {
	case "logs":
		n := req.Lines
		if n <= 0 {
			n = 200
		}
		return t.Tail(n), nil
	case "restart":
		t.Stop(context.Background(), StopTimeout, nil)
		if err := t.Start(); err != nil {
			return "", err
		}
		m.notify()
		return "restarted " + t.Ref(), nil
	case "stop":
		t.Stop(context.Background(), StopTimeout, nil)
		m.notify()
		return "stopped " + t.Ref(), nil
	case "start":
		if err := t.Start(); err != nil {
			return "", err
		}
		m.notify()
		return "started " + t.Ref(), nil
	case "send":
		if t.Info().Status != StatusRunning {
			return "", fmt.Errorf("%s is not running", t.Ref())
		}
		t.Write([]byte(req.Text + "\r"))
		return "sent to " + t.Ref(), nil
	case "diagnose":
		m.Diagnose(t)
		return "queued a report for the supervisor", nil
	}
	return "", fmt.Errorf("unknown command %q", req.Cmd)
}

// Resolve finds a terminal by "group/name", or by name when that is unique.
func (m *Manager) Resolve(ref string) (*Terminal, error) {
	var found []*Terminal
	for _, g := range m.Groups() {
		for _, t := range m.Snapshot(g) {
			if t.Ref() == ref {
				return t, nil
			}
			if t.Name == ref {
				found = append(found, t)
			}
		}
	}
	switch len(found) {
	case 0:
		return nil, fmt.Errorf("unknown terminal %q (see `anant ctl list`)", ref)
	case 1:
		return found[0], nil
	}
	return nil, fmt.Errorf("%q is ambiguous; use group/name", ref)
}

func (m *Manager) listTerminals() string {
	var b strings.Builder
	for _, g := range m.Groups() {
		for _, t := range m.Snapshot(g) {
			info := t.Info()
			status := info.Status.String()
			if info.Status == StatusExited {
				status = fmt.Sprintf("exited(%d)", info.ExitCode)
			}
			what := t.Spec.Command
			switch {
			case t.Supervisor:
				what = "(supervisor)"
			case what == "":
				what = "(shell)"
			}
			if info.AI != nil {
				what += " [ai: " + info.AI.Tool + "]"
			}
			fmt.Fprintf(&b, "%-28s %-10s %s  @ %s\n", t.Ref(), status, what, m.Cwd(t))
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// Ctl sends one request to a anant control socket.
func Ctl(socket string, req CtlRequest) (CtlResponse, error) {
	c, err := net.DialTimeout("unix", socket, 2*time.Second)
	if err != nil {
		return CtlResponse{}, err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(time.Minute))
	if err := json.NewEncoder(c).Encode(req); err != nil {
		return CtlResponse{}, err
	}
	var resp CtlResponse
	err = json.NewDecoder(c).Decode(&resp)
	return resp, err
}

// privateDir creates dir (mode 0700) or checks that an existing one is a real
// directory owned by this user and not accessible to others. On Linux the socket
// directory lives in the shared /tmp, where another user could pre-create it.
func privateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("%s is not a directory", dir)
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Getuid() {
		return fmt.Errorf("%s is owned by another user; refusing to use it", dir)
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return os.Chmod(dir, 0o700)
	}
	return nil
}

// FindSocket returns $ANANT_SOCKET, or the only running anant's socket.
func FindSocket() (string, error) {
	if s := os.Getenv("ANANT_SOCKET"); s != "" {
		return s, nil
	}
	if err := privateDir(SocketDir()); err != nil {
		return "", err
	}
	matches, _ := filepath.Glob(filepath.Join(SocketDir(), "*.sock"))
	var live []string
	for _, p := range matches {
		pid, err := strconv.Atoi(strings.TrimSuffix(filepath.Base(p), ".sock"))
		if err == nil && syscall.Kill(pid, 0) == nil {
			live = append(live, p)
		}
	}
	switch len(live) {
	case 0:
		return "", errors.New("no running anant found")
	case 1:
		return live[0], nil
	}
	return "", fmt.Errorf("several anants are running; set ANANT_SOCKET to one of: %s", strings.Join(live, ", "))
}
