#!/bin/sh
# Installs or upgrades proctor on macOS and Linux:
#   curl -fsSL https://raw.githubusercontent.com/dijgrid/proctor/main/install.sh | sh
# Set PROCTOR_BIN to install somewhere other than ~/.local/bin.
set -eu

# Everything is in a function, so that a download that is cut short runs nothing.
main() {
	from=https://github.com/dijgrid/proctor/releases/latest/download
	bin=${PROCTOR_BIN:-$HOME/.local/bin}

	case $(uname -s) in
	Darwin) os=darwin ;;
	Linux) os=linux ;;
	*) fail "This installer is for macOS and Linux. On Windows, use install.ps1." ;;
	esac
	case $(uname -m) in
	arm64 | aarch64) arch=arm64 ;;
	x86_64 | amd64) arch=amd64 ;;
	*) fail "There is no download for $(uname -m). Build it from source with Go." ;;
	esac
	file=proctor-$os-$arch

	mkdir -p "$bin"
	# Next to the final place, so that the last step swaps it in at once.
	tmp=$(mktemp -d "$bin/.proctor-install.XXXXXX")
	trap 'rm -rf "$tmp"' EXIT
	trap 'exit 1' HUP INT TERM

	curl -fsSL -o "$tmp/$file" "$from/$file" || fail "Could not download $from/$file"
	curl -fsSL -o "$tmp/SHA256SUMS" "$from/SHA256SUMS" || fail "Could not download $from/SHA256SUMS"
	want=$(awk -v f="$file" '$2 == f { print $1 }' "$tmp/SHA256SUMS")
	if command -v sha256sum >/dev/null 2>&1; then
		got=$(sha256sum "$tmp/$file")
	else
		got=$(shasum -a 256 "$tmp/$file")
	fi
	[ -n "$want" ] && [ "${got%% *}" = "$want" ] || fail "The download is damaged: its checksum is wrong. Nothing was installed."

	chmod 755 "$tmp/$file"
	version=$("$tmp/$file" version) || fail "The download does not run on this computer. Nothing was installed."
	mv -f "$tmp/$file" "$bin/proctor"
	echo "✅ Installed $version in $bin"

	found=$(command -v proctor || true)
	if [ -z "$found" ]; then
		echo "⚠️  $bin is not on your PATH. Add this line to your shell's profile, such as ~/.zshrc or ~/.bashrc:"
		echo "  export PATH=\"$bin:\$PATH\""
	elif [ "$found" != "$bin/proctor" ]; then
		echo "⚠️  \"proctor\" still runs another copy, at $found. Delete it, or put $bin earlier on your PATH."
	fi
}

fail() {
	echo "❌ $1" >&2
	exit 1
}

main
