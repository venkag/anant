#!/bin/sh
# anant installer: downloads a release binary into ~/.local/bin (no sudo needed).
#
#   curl -fsSL https://github.com/venkag/anant/releases/latest/download/install.sh | sh
#
# Environment variables:
#   ANANT_VERSION        release tag to install (default: the latest release)
#   ANANT_INSTALL_DIR    where to put the binary (default: ~/.local/bin)
#   ANANT_MODIFY_PATH    1 = add the install dir to your shell's PATH without asking,
#                        0 = never ask (default: ask when run from a terminal)
#   ANANT_DOWNLOAD_URL   base URL holding the release assets (mirrors / testing)
set -eu

REPO="venkag/anant"
BIN="anant"
INSTALL_DIR="${ANANT_INSTALL_DIR:-$HOME/.local/bin}"

if [ -t 1 ]; then
	BOLD="$(printf '\033[1m')" GREEN="$(printf '\033[32m')" YELLOW="$(printf '\033[33m')" RESET="$(printf '\033[0m')"
else
	BOLD="" GREEN="" YELLOW="" RESET=""
fi

say() { printf '%s\n' "$*"; }
step() { printf '%s==>%s %s%s%s\n' "$GREEN" "$RESET" "$BOLD" "$*" "$RESET"; }
warn() { printf '%sWarning:%s %s\n' "$YELLOW" "$RESET" "$*" >&2; }
die() { printf 'anant install: %s\n' "$*" >&2; exit 1; }

# fetch URL [FILE]: download to FILE, or to stdout when FILE is omitted.
fetch() {
	if command -v curl >/dev/null 2>&1; then
		if [ $# -eq 2 ]; then curl -fsSL "$1" -o "$2"; else curl -fsSL "$1"; fi
	elif command -v wget >/dev/null 2>&1; then
		if [ $# -eq 2 ]; then wget -qO "$2" "$1"; else wget -qO- "$1"; fi
	else
		die "curl or wget is required"
	fi
}

detect_platform() {
	case "$(uname -s)" in
	Darwin) OS=darwin ;;
	Linux) OS=linux ;;
	*) die "unsupported operating system: $(uname -s) (anant supports macOS and Linux)" ;;
	esac
	case "$(uname -m)" in
	x86_64 | amd64) ARCH=amd64 ;;
	arm64 | aarch64) ARCH=arm64 ;;
	*) die "unsupported architecture: $(uname -m)" ;;
	esac
	# An x86_64 shell under Rosetta on Apple silicon should still get the native build.
	if [ "$OS" = darwin ] && [ "$ARCH" = amd64 ] && [ "$(sysctl -n hw.optional.arm64 2>/dev/null || echo 0)" = 1 ]; then
		ARCH=arm64
	fi
}

resolve_version() {
	if [ -n "${ANANT_VERSION:-}" ]; then
		VERSION="$ANANT_VERSION"
		return
	fi
	VERSION="$(fetch "https://api.github.com/repos/$REPO/releases/latest" |
		sed -n 's/.*"tag_name": *"\([^"]*\)".*/\1/p' | head -n 1)" || true
	[ -n "$VERSION" ] || die "could not determine the latest release; set ANANT_VERSION=vX.Y.Z"
}

sha256() {
	if command -v shasum >/dev/null 2>&1; then
		shasum -a 256 "$1" | awk '{print $1}'
	elif command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$1" | awk '{print $1}'
	fi
}

# The line that puts INSTALL_DIR on PATH for the user's shell, and the file it goes in.
path_setup() {
	dir="$INSTALL_DIR"
	case "$dir" in "$HOME"/*) dir="\$HOME${dir#"$HOME"}" ;; esac
	case "$(basename "${SHELL:-sh}")" in
	zsh)
		RC="${ZDOTDIR:-$HOME}/.zshrc"
		LINE="export PATH=\"$dir:\$PATH\""
		;;
	bash)
		if [ "$OS" = darwin ]; then RC="$HOME/.bash_profile"; else RC="$HOME/.bashrc"; fi
		LINE="export PATH=\"$dir:\$PATH\""
		;;
	fish)
		RC="$HOME/.config/fish/config.fish"
		LINE="fish_add_path $dir"
		;;
	*)
		RC="$HOME/.profile"
		LINE="export PATH=\"$dir:\$PATH\""
		;;
	esac
	case "$RC" in "$HOME"/*) RC_SHOWN="~${RC#"$HOME"}" ;; *) RC_SHOWN="$RC" ;; esac
}

add_to_path() {
	mkdir -p "$(dirname "$RC")"
	if [ -f "$RC" ] && grep -qF "$LINE" "$RC"; then
		say "$RC_SHOWN already adds it to PATH."
		return
	fi
	printf '\n# Added by the anant installer\n%s\n' "$LINE" >>"$RC"
	say "Added to $RC_SHOWN."
}

main() {
	detect_platform
	resolve_version
	base="${ANANT_DOWNLOAD_URL:-https://github.com/$REPO/releases/download/$VERSION}"
	archive="${BIN}_${VERSION}_${OS}_${ARCH}.tar.gz"

	tmp="$(mktemp -d)"
	trap 'rm -rf "$tmp"' EXIT INT TERM

	step "Downloading anant $VERSION for $OS/$ARCH"
	fetch "$base/$archive" "$tmp/$archive" || die "download failed: $base/$archive"

	if fetch "$base/checksums.txt" "$tmp/checksums.txt" 2>/dev/null; then
		want="$(awk -v f="$archive" '$2 == f || $2 == "*" f {print $1}' "$tmp/checksums.txt")"
		got="$(sha256 "$tmp/$archive")"
		if [ -z "$got" ]; then
			warn "no shasum/sha256sum found; skipping checksum verification"
		elif [ -z "$want" ]; then
			die "$archive is not listed in checksums.txt"
		elif [ "$want" != "$got" ]; then
			die "checksum mismatch for $archive (expected $want, got $got)"
		fi
	else
		warn "checksums.txt not found; skipping checksum verification"
	fi

	tar -xzf "$tmp/$archive" -C "$tmp"
	src="$tmp/${archive%.tar.gz}/$BIN"
	[ -f "$src" ] || die "archive does not contain $BIN"

	step "Installing to $INSTALL_DIR/$BIN"
	mkdir -p "$INSTALL_DIR"
	# Copy then rename, so an anant that is currently running is replaced safely.
	cp "$src" "$INSTALL_DIR/.$BIN.new"
	chmod 0755 "$INSTALL_DIR/.$BIN.new"
	mv -f "$INSTALL_DIR/.$BIN.new" "$INSTALL_DIR/$BIN"
	say "Installed $("$INSTALL_DIR/$BIN" version 2>/dev/null || echo "$BIN $VERSION")."

	case ":${PATH}:" in
	*":$INSTALL_DIR:"*)
		say ""
		step "Done. Run: anant"
		return
		;;
	esac

	path_setup
	say ""
	step "Next steps"
	say "$INSTALL_DIR is not on your PATH. Add it by running:"
	say ""
	say "    echo '$LINE' >> $RC_SHOWN"
	say "    . $RC_SHOWN"
	say ""

	modify="${ANANT_MODIFY_PATH:-ask}"
	if [ "$modify" = ask ] && [ -t 1 ] && (: </dev/tty) 2>/dev/null; then
		printf 'Add it to %s for you now? [y/N] ' "$RC_SHOWN"
		read -r answer </dev/tty || answer=""
		case "$answer" in y | Y | yes | YES) modify=1 ;; *) modify=0 ;; esac
	fi
	if [ "$modify" = 1 ]; then
		add_to_path
		say "Open a new terminal (or run: . $RC_SHOWN), then run: anant"
	else
		say "Then run: anant"
	fi
}

main "$@"
