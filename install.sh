#!/bin/sh
# Installs the puzed CLI from its GitHub releases:
#
#   curl -fsSL https://raw.githubusercontent.com/puzed/cli/main/install.sh | sh
#
# It picks the binary for this OS and architecture, verifies it against the release's SHA256SUMS
# before installing anything, and installs it as `puzed` into $PUZED_INSTALL_DIR, else
# /usr/local/bin when writable, else ~/.local/bin. Running it again upgrades in place.
# PUZED_VERSION=v1.2.3 installs that release instead of the newest.
set -eu

die() {
	printf 'puzed install: %s\n' "$*" >&2
	exit 1
}

fetch() {
	if command -v curl >/dev/null 2>&1; then
		curl -fsSL --retry 3 -o "$2" "$1" || die "could not download $1"
	elif command -v wget >/dev/null 2>&1; then
		wget -q -O "$2" "$1" || die "could not download $1"
	else
		die "curl or wget is required"
	fi
}

sha256() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$1" | awk '{ print $1 }'
	elif command -v shasum >/dev/null 2>&1; then
		shasum -a 256 "$1" | awk '{ print $1 }'
	else
		die "sha256sum or shasum is required"
	fi
}

main() {
	case "$(uname -s)" in
	Linux) os=linux ;;
	Darwin) os=darwin ;;
	*) die "unsupported operating system $(uname -s); puzed is built for Linux and macOS" ;;
	esac
	case "$(uname -m)" in
	x86_64 | amd64) arch=amd64 ;;
	aarch64 | arm64) arch=arm64 ;;
	*) die "unsupported architecture $(uname -m); puzed is built for amd64 and arm64" ;;
	esac
	name="puzed-$os-$arch"
	releases="https://github.com/puzed/cli/releases"
	if [ -n "${PUZED_VERSION:-}" ]; then
		base="$releases/download/$PUZED_VERSION"
	else
		base="$releases/latest/download"
	fi

	tmp=$(mktemp -d)
	trap 'rm -rf "$tmp"' EXIT INT TERM
	fetch "$base/SHA256SUMS" "$tmp/SHA256SUMS"
	fetch "$base/$name" "$tmp/$name"
	expected=$(awk -v n="$name" '$2 == n || $2 == "*" n { print $1; exit }' "$tmp/SHA256SUMS")
	[ -n "$expected" ] || die "$name is not listed in SHA256SUMS; nothing was installed"
	actual=$(sha256 "$tmp/$name")
	[ "$expected" = "$actual" ] || die "$name does not match SHA256SUMS; nothing was installed"

	dir="${PUZED_INSTALL_DIR:-}"
	if [ -z "$dir" ]; then
		if [ -d /usr/local/bin ] && [ -w /usr/local/bin ]; then
			dir=/usr/local/bin
		else
			[ -n "${HOME:-}" ] || die "HOME is not set; set PUZED_INSTALL_DIR"
			dir="$HOME/.local/bin"
		fi
	fi
	mkdir -p "$dir" || die "cannot create $dir; set PUZED_INSTALL_DIR"
	# Copy beside the target, then rename: a running puzed is never left half-written.
	cp "$tmp/$name" "$dir/.puzed.new.$$" || die "cannot write to $dir; set PUZED_INSTALL_DIR or run with sudo"
	chmod 0755 "$dir/.puzed.new.$$"
	mv -f "$dir/.puzed.new.$$" "$dir/puzed"

	printf 'Installed puzed to %s/puzed\n' "$dir"
	case ":${PATH:-}:" in
	*":$dir:"*) ;;
	*) printf 'Add %s to your PATH to run it as `puzed`.\n' "$dir" ;;
	esac
	printf 'Next: puzed login --url https://<your Puzed Platform>\n'
}

main "$@"
