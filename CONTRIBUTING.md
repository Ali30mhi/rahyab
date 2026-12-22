# Contributing

Issues and pull requests are welcome, in English or Persian.

## Adding a mirror

1. Add it to `mirrors.json`:

   ```json
   {"name": "Example", "url": "https://mirror.example.ir/pypi/simple/"}
   ```

2. Test it, best from a connection inside Iran without a VPN:

   ```
   rahyab mirrors --test --no-proxy --mirrors=mirrors.json
   ```

3. Open a PR and paste the output.

The URL has to be the exact address the tool would use:

| List                 | Address that must answer                                |
|----------------------|---------------------------------------------------------|
| `pypi`               | `URL/pip/`                                              |
| `npm`                | `URL/semver`                                            |
| `go`                 | `URL/golang.org/x/text/@latest`                         |
| `composer`           | `URL/packages.json`                                     |
| `docker`             | `URL/v2/`                                               |
| `ubuntu`, `debian`   | `URL/dists/<codename>-updates/Release`                  |
| `alpine`             | `URL/latest-stable/main/x86_64/APKINDEX.tar.gz`         |
| `archlinux`          | `URL/lastsync`                                          |

Everything except `ubuntu` and `debian` must use `https`. Users get a new mirror within a day of the merge, without updating rahyab.

## Changing the code

You need Go and nothing else; there are no dependencies.

```
make build    # ./rahyab
make check    # what CI runs
```

| File                       | What's in it                                       |
|----------------------------|----------------------------------------------------|
| `main.go`                  | flags and commands                                 |
| `commands.go`              | doctor, fix, status, undo, mirrors                 |
| `adapters.go`, `tools.go`, `apt.go` | how each tool is read, changed and restored |
| `probe.go`, `rank.go`      | testing mirrors and choosing the best              |
| `shutdown.go`              | detecting a shutdown, the mirror list, DNS         |
| `e2e_test.go`              | fix and undo from start to end, in a sandbox       |

To support a new tool, add an `adapter` and put it in `adapters` and `toolOrder`. Undo has to take back only what the fix changed: write a test where the user edits the file in between.

## Releasing

Add the version to `CHANGELOG.md`, then push a tag such as `v0.4.0`. GitHub Actions tests, builds and publishes it.
