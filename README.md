# scripts

Tools that only make sense on my machine, one directory per feature. Each directory holds everything the feature needs (code, config, niri snippets), so changing or removing a feature touches one place.

| Directory | |
|---|---|
| `stream/` | `decks`, two mpv decks swapped on the niri dynamic cast, and the stream launcher scripts. Needs the `stream` and `deck` mpv profiles from the dotfiles' `mpv.conf`; `decks listen` queues plumbed videos through a rofi picker |
| `plumbing/` | plan9port plumber setup: rules, niri binds, and the `plumb-selection` daemon |
| `tablet-mode/` | ThinkPad X13 tablet-mode daemon and its DMS plugin |
| `homelab/` | clients for homelab services: `magnet` (transmission), `paperless` (paperless-ngx), `adguard` (pause blocking) |
| `photos/` | `photo-card`, udiskie's event hook: hands camera cards (anything with a `DCIM` folder) to `photo-import` as they mount, which copies new photos to the NAS by month through photofs, then ejects the card (log: `~/.local/state/photo-import.log`); `photo-month`, darktable's working copies: fetches a month from the NAS, clears it once it's safe there, pushes exports, and backs up darktable's databases. Needs udiskie running with the dotfiles' `udiskie` config, `photofs` and plan9port's `9pfuse`, and darktable set to never write sidecars |

`internal/` holds Go packages shared between features: `instance` keeps a daemon to one running copy through a locked PID file in `$XDG_RUNTIME_DIR`, which `<name> send`-style commands and `pkill --logpidfile --pidfile` can signal safely.

## Install

```sh
./install
```

Installs the Go programs into `~/go/bin` and links every other executable into `~/.local/bin`; both need to be on `PATH`. Then it runs each directory's own `install`, if it has one, for setup particular to that feature. Steps a script shouldn't take, like adding a niri `include` to the dotfiles, are in the feature's README; config and secrets are below.

Go programs are built at install time, so after changing one, run `./install` again. Linked scripts take effect immediately.

## Config and secrets

The `homelab/` scripts need their service URLs and some credentials, none of which go in git. Each script says what's missing if this isn't done.

**Service URLs** live in `homelab/config`, which git ignores. Copy the example and fill in each service's base URL, without a trailing slash; the scripts add the API path:

```sh
cp homelab/config.example homelab/config
```

**The NAS** for `photo-month` and `photo-import` is in `photos/config`, also ignored. It needs key-based ssh to the NAS, with rsync enabled there:

```sh
cp photos/config.example photos/config
```

**Secrets** go in the keyring through the Secret Service. Each `store` prompts for the value, so it never lands in shell history:

| Script | Secret | Store with |
|---|---|---|
| `paperless` | API token (paperless: My Profile → API Auth Token) | `secret-tool store --label='Paperless API token' service paperless` |
| `adguard` | web UI login, as `user:password` | `secret-tool store --label='AdGuard Home' service adguard` |

`magnet` needs none; Transmission's RPC only asks for its session-ID handshake.

The Secret Service is KWallet's `ksecretd`, which needs the D-Bus activation file from the dotfiles' `kwallet` package (`stow kwallet` in `~/etc`). Without it, `secret-tool` fails with `The name org.freedesktop.secrets was not provided by any .service files`.

## Tests

```sh
go test ./...
```

`stream/decks` has end-to-end tests that drive real mpv decks headlessly against fake niri, dms and rofi and a scratch plumber, so they need mpv, ffmpeg and plan9port and take about 30 s; `-short` skips them.

Languages: bash and Go, with one root `go.mod` for all Go programs.
