#!/bin/sh
# Installs the latest rahyab (or $RAHYAB_VERSION) for this OS/CPU and
# verifies its SHA-256 against the release's checksums.txt.
#
#   RAHYAB_VERSION=v0.3.2      install this version instead of the latest
#   RAHYAB_DIR=~/.local/bin    install here instead of /usr/local/bin
#   RAHYAB_SKIP_CHECKSUM=1     install even if checksums.txt can't be fetched
set -eu

repo="Ali30mhi/rahyab"

case "$(uname -s)" in
  Linux) os=linux ;;
  Darwin) os=darwin ;;
  *) echo "unsupported OS $(uname -s); on Windows download the .exe from Releases" >&2; exit 1 ;;
esac
case "$(uname -m)" in
  x86_64|amd64) arch=amd64 ;;
  aarch64|arm64) arch=arm64 ;;
  armv6l|armv7l) arch=arm ;;
  *) echo "unsupported CPU $(uname -m)" >&2; exit 1 ;;
esac

# Resolve the tag first and download everything from that exact release:
# the /latest/download/ shortcut can serve the previous release for a few
# minutes after a new one, and the binary and checksums must match.
tag="${RAHYAB_VERSION:-}"
if [ -z "$tag" ]; then
  tag=$(curl -fsSI "https://github.com/$repo/releases/latest" | tr -d '\r' |
    awk 'tolower($1) == "location:" { n = split($2, p, "/"); print p[n] }')
fi
if [ -z "$tag" ]; then
  echo "couldn't find the latest release" >&2
  exit 1
fi

base="https://github.com/$repo/releases/download/$tag"
name="rahyab-$os-$arch"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

echo "downloading rahyab $tag ($name)..."
curl -fL --retry 3 -o "$tmp/$name" "$base/$name"

if curl -fsL --retry 3 -o "$tmp/checksums.txt" "$base/checksums.txt"; then
  want=$(awk -v n="$name" '$2 == n || $2 == "*"n {print $1}' "$tmp/checksums.txt")
  if command -v sha256sum >/dev/null 2>&1; then
    got=$(sha256sum "$tmp/$name" | awk '{print $1}')
  else
    got=$(shasum -a 256 "$tmp/$name" | awk '{print $1}')
  fi
  if [ -z "$want" ] || [ "$want" != "$got" ]; then
    echo "checksum mismatch, not installing" >&2
    exit 1
  fi
  echo "checksum ok"
elif [ "${RAHYAB_SKIP_CHECKSUM:-}" = 1 ]; then
  echo "warning: no checksums.txt, installing without verification" >&2
else
  echo "couldn't download checksums.txt, so the file can't be verified; not installing" >&2
  echo "(try again, or set RAHYAB_SKIP_CHECKSUM=1 to install anyway)" >&2
  exit 1
fi

dest="${RAHYAB_DIR:-/usr/local/bin}"
# The directory may not exist yet (e.g. /usr/local/bin on a new Mac).
sudo=""
if ! mkdir -p "$dest" 2>/dev/null || [ ! -w "$dest" ]; then
  sudo=sudo
  sudo mkdir -p "$dest"
fi
# Not mv: that would leave a program people run with sudo owned by a normal user.
$sudo install -m 755 "$tmp/$name" "$dest/rahyab"
echo "installed to $dest/rahyab"
"$dest/rahyab" version
case ":$PATH:" in
  *":$dest:"*) ;;
  *) echo "note: $dest is not in your PATH; add it to your shell profile" ;;
esac
