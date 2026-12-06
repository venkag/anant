# Contributing to anant

Thanks for your interest in anant! Bug reports, fixes, docs and new features are all welcome. This guide
covers how to get set up and what reviewers will look for.

## Before you start

- **Bugs:** open an issue first. Include your OS, terminal emulator, shell, the output of `anant version`,
  and your config with any secrets removed. Terminal rendering bugs are very hard to reproduce without
  the emulator and shell.
- **Features:** open an issue (or a discussion) describing the problem before you write a lot of code,
  so we can agree on the approach. Small fixes can go straight to a pull request.
- **Security issues:** don't open a public issue. See [SECURITY.md](SECURITY.md).

## Development setup

You need Go (the version in `go.mod`) on macOS or Linux.

```sh
git clone https://github.com/venkag/anant && cd anant
make            # builds bin/anant
make run ARGS="-c anant.yaml"
```

| Command | |
|---|---|
| `make test` | Unit tests |
| `make e2e` | End-to-end tests: drive the real binary in a pty (about 30 s) |
| `make check` | `go vet` + unit + end-to-end tests; run this before opening a pull request |
| `make fmt` | `gofmt` the tree (CI fails on unformatted code) |
| `make audit` | `govulncheck`, `staticcheck` and `gosec`, as CI runs them |
| `make help` | Every target |

To try changes without touching your real sessions, point anant at a scratch state directory:
`ANANT_STATE_DIR=$(mktemp -d) ./bin/anant`.

## Where things live

| Path | |
|---|---|
| `main.go` | CLI: subcommands, flags, `anant ctl` client |
| `internal/config` | YAML config, defaults, validation, layered env and env files |
| `internal/session` | Terminals (pty + emulator), groups, hooks, AI-session restore, the supervisor and the control socket |
| `internal/ui` | Bubble Tea UI: sidebar, header buttons, mouse, the `ctrl+/` command bar |
| `internal/ai` | Detecting AI agents in a terminal's process tree, and their resume commands |
| `internal/state` | Saved sessions in `~/.local/state/anant` |
| `internal/vt10x` | Vendored terminal emulator (see below) |
| `install.sh` | The `curl \| sh` installer |
| `tools/demogif` | Records `docs/demo.gif` |

## Guidelines

- **Every action should be reachable without leaving the terminal.** If you add an action, give it a
  clickable button or a `/command` in the command bar (`internal/ui/commands.go`), not only a key in
  the keyboard sidebar. Keys typed in a terminal belong to that terminal.
- **Tests:** new behaviour needs a test. Use unit tests for logic. When the behaviour is only visible
  in the real UI, extend `e2e_test.go`: its harness can type, click (`h.click("label")`) and wait for
  text on screen.
- **Keep the supervisor contract.** The AI supervisor only receives the final output of a terminated
  process. Don't add features that stream running terminals to it.
- **The vendored emulator:** `internal/vt10x` is a modified copy of
  [hinshun/vt10x](https://github.com/hinshun/vt10x) (MIT; keep its `LICENSE`). Keep changes there
  small and covered by tests (see `history_test.go`). Note any change in `doc.go`.
- **GitHub Actions:** pin every action to a full commit SHA with the version in a comment
  (`uses: owner/action@<sha> # vX.Y.Z`). Dependabot keeps them current.
- **Dependencies:** avoid adding new ones unless they clearly pay off. Upgrading
  `charmbracelet/x/ansi` or similar shared modules can break bubbletea/lipgloss, so test thoroughly.
- **Docs:** if behaviour, flags, config or keys change, update `README.md`. If the example config is
  affected, update `anant.yaml` too (it is also what `anant init` writes).
- **The demo gif:** only regenerate `docs/demo.gif` (`make demo-gif`, macOS only) when your change
  visibly affects the UI, and commit it in its own commit.

## Pull requests

1. Fork, then branch from `main`.
2. Keep each pull request to one change. Write commit messages that explain *why*, not just *what*.
3. Run `make fmt check`, and `make audit` if you touched dependencies, process handling, the control
   socket, the installer or the supervisor.
4. Open the pull request. Describe the problem, how you solved it, and how you tested it. Mention the
   terminal and OS you tried it on.

CI runs formatting, vet, unit and end-to-end tests on Linux and macOS, `govulncheck`, `staticcheck` and
an installer check. CodeQL and `gosec` report to code scanning. A
maintainer will review. Pull requests are squash-merged.

## Releases

Maintainers release by pushing a `v*` tag. CI then builds the binaries, `checksums.txt` and
`install.sh`, and publishes them as a GitHub release.

## License

By contributing, you agree that your contributions are licensed under the [MIT License](LICENSE).
