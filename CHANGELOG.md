# Changelog

## v0.4.0

### Fixed

- **Undo no longer throws away your own edits.** For Docker, uv, apt, apk and pacman it used to put the whole old file back. Settings you added to `daemon.json` after `rahyab fix` were lost, and undoing after a release upgrade brought the old release's apt sources back. Now only the mirror goes back.
- `rahyab undo` and `rahyab status` work without sudo after `sudo rahyab fix`. Before, `rahyab undo npm` stopped with "permission denied".
- composer: `status` shows the mirror, and `undo` works. Current Composer versions didn't answer the way rahyab asked.
- apt: `status` and `undo` recognize mirrors that came from `--mirrors=FILE` or a newer mirror list.
- docker: mirrors with a path in their URL are only used when nothing else works. Older Docker versions such as 20.10 refuse to start with one.
- uv: an `index-url` line with a comment after it is replaced instead of duplicated.
- pip: `PIP_CONFIG_FILE` is respected when reading the current setting.
- LMDE and other Debian derivatives are tested with the right Debian release.
- `rahyab doctor` no longer blames DNS when you're behind a proxy.
- Undo info no longer gets stuck when you already reset a tool yourself.
- `rahyab fix apt` without sudo says so right away, not after testing every mirror.

### Added

- `--json` for `doctor`, `status` and `mirrors`.
- `--print` writes only the commands to stdout, so the output can be saved as a script.
- Mirrors: Runflare for composer, Alpine and Arch; Chabokan for PyPI and npm.
- `rahyab doctor` checks Packagist.
- Builds for Linux on 32-bit ARM (Raspberry Pi) and Windows on ARM.
- Tab completion for `rahyab status TOOL` and for flags with a value in bash.

### Changed

- `install.sh` refuses to install a file it can't verify (`RAHYAB_SKIP_CHECKSUM=1` overrides), and the installed program belongs to root when sudo was used.

## Older versions

See the [releases page](https://github.com/Ali30mhi/rahyab/releases).
