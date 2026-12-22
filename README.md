# rahyab 🧭

<p align="center">
  <img src="docs/promo.svg" alt="rahyab demo" width="680">
</p>

<p align="center">
  <a href="https://github.com/Ali30mhi/rahyab/actions/workflows/ci.yml"><img src="https://github.com/Ali30mhi/rahyab/actions/workflows/ci.yml/badge.svg?branch=main" alt="CI"></a>
  <a href="https://github.com/Ali30mhi/rahyab/releases/latest"><img src="https://img.shields.io/github/v/release/Ali30mhi/rahyab" alt="Latest release"></a>
  <a href="LICENSE"><img src="https://img.shields.io/github/license/Ali30mhi/rahyab" alt="License: MIT"></a>
</p>

[فارسی](README.fa.md) · [Changelog](CHANGELOG.md) · [Contributing](CONTRIBUTING.md)

**One command, and pip, uv, npm, pnpm, yarn, go, composer, docker, apt, apk and pacman work again in Iran, even during an internet shutdown.**

rahyab tests every known mirror *for real*, checks that each one is up to date, picks the best one and configures your tools. Everything is reversible with `rahyab undo`.

## Example

[![rahyab fix --no-proxy](docs/demo.svg)](docs/demo.svg)

Here IranServer is the **fastest** apt mirror, but it's **11 days behind**. A tool that only measures speed would pick it. rahyab skips it and picks ArvanCloud, updated 2 hours ago.

## Why rahyab

- **Built for shutdowns.** When the international internet is down, rahyab notices within 3 seconds and uses Iranian mirrors only. The mirror list is built in, so it needs nothing from outside Iran.
- **Real requests, not ping.** It asks each mirror for exactly what your package manager would, and checks the answer. For Docker it does the real pull handshake (token, then manifest). For Go it also checks the checksum database, without which `go get` fails during a shutdown.
- **Freshness, not just speed.** Compares package versions and apt release dates. Mirrors more than 2 days behind are skipped, and between two close mirrors the fresher one wins.
- **Fallbacks.** Docker and pacman get up to 3 mirrors and Go gets 2, so one mirror going down doesn't break your build.
- **No change for the sake of change.** If the official source is the best (e.g. on a VPN), it keeps it.
- **Safe.** Undo info is saved before anything is touched, and undo takes back only what rahyab changed: settings you edited in the meantime stay. Files are written atomically, and if Docker won't start with the new config it's rolled back. Security repos and third-party apt repos (Docker's, PPAs) are never touched.
- **Clear output.** Colored results, a progress spinner while mirrors are tested, plain text in pipes and CI (`--no-color` or `NO_COLOR=1` turn colors off).
- **Single binary** for Linux, macOS and Windows. No Python.

## Install

**Linux and macOS**

```
curl -fsSL https://raw.githubusercontent.com/Ali30mhi/rahyab/main/install.sh | sh
```

It picks the right build for your system and verifies its checksum. To install without sudo:

```
curl -fsSL https://raw.githubusercontent.com/Ali30mhi/rahyab/main/install.sh | RAHYAB_DIR="$HOME/.local/bin" sh
```

**With Go:** `go install github.com/Ali30mhi/rahyab@latest`

**Windows:** download `rahyab-windows-amd64.exe` (or `arm64`) from [Releases](https://github.com/Ali30mhi/rahyab/releases) and run it in PowerShell.

**Can't reach GitHub?** Get the file for your system from someone who has it (a Telegram group, a USB stick) together with `checksums.txt`, and check it before running it:

```
sha256sum rahyab-linux-amd64            # Linux
shasum -a 256 rahyab-darwin-arm64       # macOS
Get-FileHash rahyab-windows-amd64.exe   # Windows PowerShell
```

The result must match the line for that file in `checksums.txt`. Then on Linux/macOS: `chmod +x rahyab-* && sudo mv rahyab-* /usr/local/bin/rahyab`.

## Usage

```
rahyab doctor            # what's blocked? (changes nothing)
rahyab fix               # pip, uv, npm, pnpm, yarn, go, composer (your user settings)
sudo rahyab fix          # docker, apt, apk, pacman (system settings)
rahyab fix pip npm       # only these
rahyab fix --dry-run     # show what would change
rahyab status            # current settings (rahyab status npm: just one)
rahyab mirrors           # list known mirrors
rahyab mirrors --test    # test them from here (changes nothing)
rahyab undo              # restore (sudo rahyab undo for system tools)
rahyab undo npm          # restore just one tool
```

Flags can go anywhere: `rahyab --no-proxy doctor` works, and so do `--timeout 5s` and `--timeout 5`.

**Tab completion:**

```
source <(rahyab completion bash)                              # bash (add to ~/.bashrc)
source <(rahyab completion zsh)                               # zsh  (add to ~/.zshrc)
rahyab completion fish > ~/.config/fish/completions/rahyab.fish
rahyab completion powershell | Out-String | Invoke-Expression # PowerShell (add to $PROFILE)
```

**On a VPN?** By default rahyab tests the same route your tools use (including `HTTP(S)_PROXY`), so the result works for you right now. Add `--no-proxy` to test the direct Iranian network instead.

**Dockerfiles and scripts:** `--print` shows the commands instead of running them. Run it on your machine and put the output in a `RUN` line:

```
rahyab fix pip apt --print --no-proxy
```

Only the commands go to stdout, so `rahyab fix pip apt --print > mirrors.sh` gives you a clean script.

**JSON:** `doctor`, `status` and `mirrors` take `--json` for scripts and monitoring:

```
rahyab status --json
rahyab mirrors npm --test --json | jq '.[].mirrors[] | select(.test.ok) | .url'
```

**Settings not taking effect?** Variables like `PIP_INDEX_URL`, `UV_DEFAULT_INDEX`, `NPM_CONFIG_REGISTRY`, `YARN_REGISTRY`, `GOPROXY` and `COMPOSER_REPO_PACKAGIST` in your shell override config files. rahyab tells you when one is set.

## During an internet shutdown

- **Get rahyab now.** It works fully offline once you have it.
- **Check your DNS.** If your DNS server is outside Iran (like `8.8.8.8` or `1.1.1.1`), nothing resolves during a shutdown, not even Iranian mirrors. Use your ISP's DNS. `rahyab doctor` checks this for you.
- **Go:** rahyab prefers mirrors that serve Go's checksum database. If the only working one doesn't, it tells you how to turn the check off and back on.
- **Some mirrors are caches.** They only have packages someone downloaded before the shutdown. rahyab points these out.
- **Mirror list:** while the internet is up, rahyab fetches the latest list from this repo once a day and keeps a copy, so new mirrors reach you without a new version.

## Supported

| Tool     | Automatic | Notes                                                       |
|----------|-----------|-------------------------------------------------------------|
| pip      | ✅        | user config, no root                                        |
| uv       | ✅        | `index-url` in your `uv.toml`, no root                      |
| npm      | ✅        | user config, no root                                        |
| pnpm     | ✅        | user config, no root                                        |
| yarn     | ✅        | yarn 1 and yarn 2+ (`npmRegistryServer`), no root           |
| go       | ✅        | `GOPROXY`, with a fallback mirror                           |
| composer | ✅        | global `repos.packagist`, no root                           |
| docker   | ✅ Linux  | up to 3 mirrors; Docker Desktop: shows the setting to paste |
| apt      | ✅ Linux  | Ubuntu/Debian main archive, needs sudo                      |
| apk      | ✅ Linux  | Alpine `/etc/apk/repositories`, needs root                  |
| pacman   | ✅ Linux  | up to 3 mirrors on top of the Arch mirrorlist, needs sudo   |

## Contributing

Know a mirror? Add it to `mirrors.json` and open a PR. No Go knowledge needed. Test it first with `rahyab mirrors --test --mirrors=mirrors.json`. Mirrors inside Iran that work during a shutdown are the most valuable. See [CONTRIBUTING.md](CONTRIBUTING.md) for the rest.

Mirror data is based on the community-maintained [Mirava](https://github.com/MiravaOrg/Mirava) project. Thank you!

## License

MIT
