# scripts

Tools that only make sense on my machine, one directory per feature. Each directory holds everything the feature needs (code, config, niri snippets), so changing or removing a feature touches one place.

| Directory | |
|---|---|
| `stream/` | `decks`, two mpv decks swapped on the niri dynamic cast, and the stream launcher scripts. Needs the `stream` and `deck` mpv profiles from the dotfiles' `mpv.conf`; `decks listen` queues plumbed videos through a rofi picker |
| `plumbing/` | plan9port plumber setup: rules, niri binds, and the `plumb-selection` daemon |
| `tablet-mode/` | ThinkPad X13 tablet-mode daemon and its DMS plugin |
| `homelab/` | clients for homelab services: `magnet` (transmission), `paperless` (paperless-ngx), `adguard` (pause blocking) |

`internal/` holds Go packages shared between features: `instance` keeps a daemon to one running copy through a locked PID file in `$XDG_RUNTIME_DIR`, which `<name> send`-style commands and `pkill --logpidfile --pidfile` can signal safely.

## Install

```sh
./install
```

Installs the Go programs into `~/go/bin` and links every other executable into `~/.local/bin`; both need to be on `PATH`. Then it runs each directory's own `install`, if it has one, for setup particular to that feature. Steps a script shouldn't take, like adding a niri `include` to the dotfiles, are in the feature's README.

The `homelab/` scripts read their service URLs from `homelab/config`, which git ignores. Start from the example:

```sh
cp homelab/config.example homelab/config
```

Go programs are built at install time, so after changing one, run `./install` again. Linked scripts take effect immediately.

## Tests

```sh
go test ./...
```

`stream/decks` has end-to-end tests that drive real mpv decks headlessly against fake niri, dms and rofi and a scratch plumber, so they need mpv, ffmpeg and plan9port and take about 30 s; `-short` skips them.

Languages: bash and Go, with one root `go.mod` for all Go programs.
