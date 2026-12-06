# Security policy

## Supported versions

Security fixes go into the latest release. Please upgrade (re-run the installer) before reporting, in
case the issue is already fixed.

## Reporting a vulnerability

**Please don't open a public issue, discussion or pull request for security problems.**

Report them privately with GitHub's **Security → Report a vulnerability** on this repository. Include:

- what an attacker can do, and what they need first (local user, a crafted config, a malicious
  repository, network access, …),
- steps to reproduce, ideally with a minimal `anant.yaml`,
- the output of `anant version`, plus your OS and shell.

You'll get an acknowledgement, and we'll keep you updated while a fix is prepared. Once a fixed release
is out, the advisory is published. You'll be credited unless you'd rather not be.

## Security model

anant is a local tool. Knowing what it trusts helps you judge whether something is a vulnerability.

**Config files are code.** `init`, `deinit` and `command` entries run as shell commands with your
privileges, the same as a `Makefile` or a shell script. Only run `anant -c` on configs you trust.
anant never loads a config you didn't point it at.

**The control socket is only for your user.** While anant runs, it listens on a unix socket
(`$TMPDIR/anant-<uid>/<pid>.sock`, also exported as `$ANANT_SOCKET`). Through `anant ctl`, anything
that can connect can read terminal output, restart terminals and type into them. Only your user can
connect: the socket is mode `0600`, and anant refuses to use a socket directory that is a symlink or
owned by another user (it resets the directory to mode `0700`). Note that any process running as you,
including the programs in your terminals and AI agents, can use it. That is by design.

**The AI supervisor sends terminal output to an AI agent.** When a watched terminal terminates, the last
`tail_lines` of its output are pasted into the agent you configured (`claude` by default). That agent may
send them to its provider. Running terminals are never sent. If your processes print secrets, narrow
what is sent with `supervisor.watch` and `tail_lines`, or don't enable the supervisor. The agent acts
with your privileges, subject to its own permission settings.

That output can contain attacker-controlled text (for example, logged request data), so it is a
prompt-injection channel. anant labels it as untrusted data in every report and in the agent's briefing.
The real safeguard is the agent's own permission prompts, so don't run the supervisor with permission
checks disabled.

**Saved sessions** in `~/.local/state/anant` (mode `0700`, files `0600`) hold terminal names, working
directories and AI session ids. They don't hold terminal output or environment values.

**Environment files** (`env_files`) are read when anant starts and passed to the processes it runs. They
are never written to disk by anant.

**The installer** downloads release archives over HTTPS from GitHub and checks them against the
release's `checksums.txt`. That catches corrupted downloads, but the checksums come from the same
release, so on their own they don't prove where a file came from. For that, every release archive (and
`install.sh`) has a signed build-provenance attestation from the release workflow. Verify one with the
GitHub CLI:

```sh
gh attestation verify anant_v0.1.0_darwin_arm64.tar.gz --repo venkag/anant
```

In scope: anything that lets another user, a remote party, or content inside a terminal (for example a
crafted escape sequence) break these boundaries. Out of scope: a config you chose to run doing what it
says, and an AI agent you enabled acting within its own permissions.

## How the code is checked

- **CI** runs `govulncheck`, which fails the build if anant's code reaches a known-vulnerable function in
  Go or a dependency. It also runs `staticcheck`.
- **Code scanning** runs CodeQL (Go and the workflows, `security-extended` queries) and `gosec` on every
  change and weekly. Findings go to the Security tab.
- **Dependabot** proposes Go module and GitHub Actions updates weekly. Actions are pinned to commit
  SHAs, and release builds run without caches.

Run the same checks locally with `make audit`.
