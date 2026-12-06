# Anant

[![CI](https://github.com/venkag/anant/actions/workflows/ci.yml/badge.svg)](https://github.com/venkag/anant/actions/workflows/ci.yml)

A Go TUI for running named groups of terminals and keeping track of them, including
the AI coding agents (Claude Code, Codex, Gemini, opencode, aider, …) running inside them.
It's inspired by herdr.

![anant demo: one window with every terminal; a crashing worker is reported to the AI supervisor](docs/demo.gif)

- **Groups**: named sets of terminals that are started, stopped and resumed together.
- **Terminals**: each one has `init` commands, a long-running `command` and `deinit` commands.
- **Global and group hooks**: `init` / `deinit` at the global level and per group.
- **Environment**: `env` and `env_files` (dotenv) at the global, group and terminal level, layered in that order.
- **AI session tracking**: anant detects agents in every terminal (including ones you start by hand),
  shows them in the sidebar, and records their session ids. If anant closes prematurely
  (crash, `kill`, terminal window closed), the next launch resumes them automatically.
- **Copying**: drag in a terminal to select text, and it's copied when you release. Click the `⌂ dir` label
  in the header (or press `c`) to copy the terminal's current working directory.
- **Clickable controls**: new shell, restart, stop/start, close, copy and quit are buttons, so you never
  have to leave the terminal to use them.

## Install

```sh
curl -fsSL https://github.com/venkag/anant/releases/latest/download/install.sh | sh
```

The installer downloads the release for your OS (macOS or Linux, amd64 or arm64) and verifies its
checksum. It installs `anant` into `~/.local/bin`, with no sudo needed. If that directory isn't on your
`PATH`, it prints the line to add for your shell (zsh, bash or fish) and offers to add it for you.

| Variable | |
|---|---|
| `ANANT_VERSION=v0.2.0` | Install a specific release (default: latest) |
| `ANANT_INSTALL_DIR=~/bin` | Install somewhere else |
| `ANANT_MODIFY_PATH=1` / `0` | Add to `PATH` without asking / never ask |

To uninstall: `rm ~/.local/bin/anant` (saved sessions live in `~/.local/state/anant`).

**From source** (Go 1.26+):

```sh
go install github.com/venkag/anant@latest
# or
git clone https://github.com/venkag/anant && cd anant && make install   # → ~/.local/bin
```

Then:

```sh
anant                      # no config: one shell, add more with + new
anant init                 # optional: write an example anant.yaml
anant -c anant.yaml        # use it
```

### Development

`make test` runs the unit tests and `make e2e` runs the end-to-end tests, which drive the real binary in a
pty. `make check` runs vet plus both. `make dist VERSION=v1.2.3` builds the release archives, and
`make help` lists everything. CI runs on Linux and macOS. `make audit` runs the security checks
(`govulncheck`, `staticcheck`, `gosec`). Pushing a `v*` tag publishes a GitHub release with binaries,
`checksums.txt`, `install.sh` and signed build-provenance attestations (see [SECURITY.md](SECURITY.md)).

### Without a config file

A config file is used only when you point to it with `-c/--config`. anant never picks up
`./anant.yaml` or a file in your home directory on its own. Without `-c`, anant starts a session named after the current directory with
one shell. Add terminals with the `+ new` button (or `n`) and close them with `✕ close` (or `enter` once they've exited).
AI agents are still tracked, and a premature close resumes them next time. A name is optional:

```sh
anant                # session "myproj" in ./myproj
anant scratch        # session "scratch"
anant resume scratch # restore it, including its ad-hoc shells, from any directory
anant resume backend # a configured group: reuses the config file its session was started with
anant list           # saved sessions and where they live
```

Directories with the same base name get a short hash suffix, so their sessions don't collide.

## Commands

| Command | |
|---|---|
| `anant [-c PATH] [group…]` / `anant up …` | Start groups from the config file (without `-c`: a single-shell session). Recorded AI sessions are restored only if the last run was premature. |
| `anant resume <group…>` | Start groups and always restore their recorded AI sessions. |
| `anant list` | Configured groups (or, without a config, all saved sessions), their last run, whether it closed prematurely, and its AI sessions. |
| `anant status [group]` | Saved terminals, working directories, AI session ids and resume commands. |
| `anant delete <session…>` / `anant delete --all` | Delete saved sessions (alias `rm`). Running sessions are skipped. |
| `anant validate -c PATH` | Check a config file. |
| `anant version` | Print the version. |

Flags: `-c/--config PATH`, `--restore-ai` (always restore), `--no-restore` (never restore).

A config file is loaded only from `-c/--config`. The one exception is `anant resume <group>`, which reuses
the config file recorded in that group's saved session.
State is kept in `~/.local/state/anant/sessions/<group>.json` (`$ANANT_STATE_DIR` overrides it).

## Keys

**Terminal mode** (the default): all keys go to the terminal. Use the mouse buttons below, or
`ctrl+g` to switch to the keyboard sidebar.
Once a terminal's process has exited (e.g. you typed `exit`), `enter` closes it and `r` restarts it.

**Command bar** (`ctrl+/`, from anywhere): type a command and press `enter`. While the bar is open,
nothing you type reaches the terminal. A plain `/` always goes to the terminal, so shell paths and
Claude Code's own `/commands` aren't affected. The leading `/` is optional in the bar. `tab` completes
command names and their arguments, `↑`/`↓` recall earlier commands, and `esc` cancels. Unique prefixes
work, so `/clo` runs `/close`. Pressing `ctrl+/` twice sends it to the terminal (readline's undo).

| Command | |
|---|---|
| `/new [group]` | Open a new shell (in the current or named group) |
| `/close` · `/restart` · `/stop` · `/start` | Act on the current terminal |
| `/go <terminal>` · `/next` · `/prev` | Switch terminals (`name` or `group/name`, prefixes work) |
| `/supervisor` · `/diagnose` | Start or show the AI supervisor · send this terminal's output to it |
| `/copy` · `/copydir` | Copy the visible screen / the working directory |
| `/latest` | Scroll back to the live screen |
| `/sidebar` | Switch to the keyboard sidebar |
| `/quit` · `/quit-keep-ai` | Quit (the second one resumes AI sessions on the next launch) |
| `/help` | List the commands |

**Sidebar mode**:

| Key | Action |
|---|---|
| `j`/`k`, `↑`/`↓` | Select terminal |
| `J`/`K` | Jump to next / previous group |
| `enter`, `i`, `ctrl+g` | Focus the terminal |
| `n` | New ad-hoc shell in the current group (in the selected terminal's cwd) |
| `x` | Close the terminal (stops it and runs its `deinit`; configured terminals come back on the next launch) |
| `r` / `s` / `S` | Restart / stop / start the terminal (stop runs its `deinit`) |
| `c` | Copy the terminal's working directory |
| `y` | Copy the visible screen |
| `pgup` / `pgdown` / `G` | Scroll back / forward / to the live screen |
| `q` | Quit immediately. Stops everything cleanly, and AI sessions aren't resumed next time. |
| `Q` | Quit, but resume the AI sessions on the next launch |

**Mouse**: everything is clickable, so you don't need to leave the terminal (and keys keep going to it):

| Where | Buttons |
|---|---|
| Header | `⌂ dir ⧉` copies the working directory · `↻ restart` · `■ stop` / `▶ start` · `✕ close` |
| Header, while scrolled back | `↑ offset/history` indicator · `⤓ latest` returns to the live screen |
| Sidebar | click a terminal to select it · `+ new` on a group adds a shell to it · `⧉ copy screen` · `quit anant` (quits immediately) |

**Scrolling**: the mouse wheel scrolls each terminal's scrollback (5000 lines), and typing jumps back to
the live screen. Apps that ask for mouse events get wheel events. Full-screen apps without mouse
support (`less`, `man`) get arrow keys, as they would in a regular terminal. In the keyboard sidebar,
`pgup`/`pgdown` scroll and `G` returns to the bottom.

Drag in the terminal to select text; it's copied when you release. Over SSH, copying also sends
OSC 52, so it reaches your local clipboard.

## Configuration

See [`anant.yaml`](anant.yaml), a complete example you can run with `anant -c anant.yaml`. In brief:

```yaml
env: {PROJECT_ROOT: ${PWD}}
env_files: [.env]            # end a name with "?" to make it optional (use block style in YAML)
init:   [docker compose up -d db]
deinit: [docker compose down]

groups:
  - name: backend
    cwd: ~/code/backend
    autostart: true
    env_files: [.env.local]
    init: [make deps]
    terminals:
      - name: api
        init: [source .venv/bin/activate]
        command: make run
        deinit: [rm -f /tmp/api.sock]
      - name: agent            # no command → interactive shell; run `claude` here
      - name: worker
        command: ./worker
        interactive: false     # exec directly; enables restart policies
        restart: on-failure    # never | on-failure | always
```

How each part runs:

- **Interactive terminals** (the default) start your login shell in a pty. anant types each `init` command
  and then the `command` into it, so `source`, `nvm use` and similar affect the long-running process. When the
  command exits, you're left with the shell.
- **`interactive: false`** runs `init && … && command` with `shell -c`. No shell is left behind afterwards, and the command's exit status is kept.
- **`deinit`** commands run outside the pty, with the same environment and directory, after the terminal is stopped.
- **Order**: global init → group init → terminals start. On quit, terminals stop (in parallel) and run their
  deinit → group deinit → global deinit.
- **Variables** exported to every process: `ANANT=1`, `ANANT_CONFIG`, `ANANT_GROUP`, `ANANT_TERMINAL`.

### AI supervisor

The supervisor is an AI session (Claude Code by default) that diagnoses terminals whose process
terminates. It runs in its own `◎ supervisor` terminal, so you can watch it and approve its actions.

- **What it receives:** only the final output of a process that terminated. Running terminals are never
  streamed to it. When a watched terminal's command exits, anant snapshots that output and pastes a report
  starting with `[anant]` into the supervisor. Reports wait until the agent is idle, and terminals that die
  together go out as one message.
- **What it can do:** it uses `anant ctl` to read more of a terminal's output and to restart it once
  it has fixed the cause.
- **Starting it:** set `supervisor.enabled`, pass `--supervisor`, or use `/supervisor` at any time.
  `/diagnose` (or the `◎ diagnose` button on an exited terminal) sends a terminal's output on demand.

```yaml
supervisor:
  enabled: true
  command: claude              # the briefing is appended as its first prompt
  instructions: Run `make test` after fixing.  # appended to the briefing
  on_exit: failure             # failure (default: non-zero or unknown) | any | never
  watch: [api, worker]         # default: every terminal
  tail_lines: 80               # how much final output each report includes
  cooldown: 30s                # per terminal, so crash loops don't flood it
```

Terminals with `interactive: false` report their real exit code. For a command typed into an interactive
shell, anant notices it has gone from the process tree but can't see the exit code. Prefer
`interactive: false` for services you want supervised. If anant closes prematurely, the supervisor's AI
session is resumed with the rest.

`anant ctl` works from any terminal inside anant (it uses `$ANANT_SOCKET`):

```sh
anant ctl list                      # terminals, status, commands
anant ctl logs app/api --lines 200  # recent output
anant ctl restart api               # stop (runs deinit) and start again
anant ctl stop|start|diagnose <terminal>
anant ctl send <terminal> <text>    # type a line into a terminal
```

### AI agents

anant polls each terminal's process tree every 2s. It recognises agents by executable name and looks
through `node`, `bun`, `python` and shell wrappers. For Claude Code, the exact session id comes from
`~/.claude/projects/<cwd>/<id>.jsonl`, so it's resumed with `claude --resume <id>`. Other tools fall back
to their "resume last" command. Override these, or add your own tools:

```yaml
ai_tools:
  - name: claude
    match: [claude]
    resume: claude --resume {session_id}
    resume_last: claude --continue
  - name: mytool
    resume_last: mytool --continue
```

The built-in resume commands for tools other than Claude are best-effort. Check them against the CLI version you have.

Sidebar icons: `●` running (green idle, yellow producing output), `◆`/`◇` AI agent working/waiting,
`✕` failed, `○` exited, `■` stopped.

## Tests

```sh
go test ./...                       # unit tests
go test -tags e2e -run TestE2E .    # drives the real binary in a pty: AI detection, kill -9 recovery,
                                    # hooks, env files, mouse selection and directory copy
```

## Limitations

- Clicks and drags are used by anant for selection and buttons, so apps inside the terminal only receive wheel events.
- Wide (CJK/emoji) characters are drawn one cell wide.
- There's no detach/daemon. Terminals live as long as the anant process.

## Contributing

Contributions are welcome. See [CONTRIBUTING.md](CONTRIBUTING.md), and report security issues
privately as described in [SECURITY.md](SECURITY.md). anant is released under the [MIT License](LICENSE).
