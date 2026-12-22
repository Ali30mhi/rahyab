# Security

rahyab changes where your packages come from, so reports are taken seriously.

Please report a vulnerability privately through [GitHub's report form](https://github.com/Ali30mhi/rahyab/security/advisories/new). If that form isn't available, open an issue that only asks for a private contact, without details. The latest release is the supported version.

## What to know about mirrors

- A mirror sees which packages you download, and it could serve altered ones.
- apt, apk and pacman check signatures, so an altered package is rejected.
- Go checks modules against the checksum database unless you turn it off.
- pip, uv, npm, pnpm, yarn, composer and docker trust the server they download from. Lock files with hashes (`package-lock.json`, `uv.lock`, `pip --require-hashes`) and image digests protect you if they were created from the official source.
- `rahyab undo` returns to the official sources whenever you want.
