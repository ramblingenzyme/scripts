# scripts

Tools that only make sense on my machine, one directory per feature. Each directory holds everything the feature needs (code, config, niri snippets), so changing or removing a feature touches one place.

| Directory | |
|---|---|
| `stream/` | `decks`, two mpv decks swapped on the niri dynamic cast, and the stream launcher scripts. Needs the `stream` and `deck` mpv profiles from the dotfiles' `mpv.conf`; `decks listen` queues plumbed videos through a rofi picker |
| `plumbing/` | plan9port plumber setup: rules, niri binds, and `services/plumb-selection`, the daemon that picks which selection to plumb |
| `tablet-mode/` | ThinkPad X13 tablet-mode daemon and its DMS plugin |
| `homelab/` | clients for homelab services: `magnet` (transmission), `paperless` (paperless-ngx), `adguard` (pause blocking); and `services/ebookfs` and `services/homefs`, runit services keeping those mounted at `~/n/ebookfs` and `~/n/home`, remounting when they stop answering (logs in `~/.local/state/ebookfs-mount` and `homefs-mount`); and `officeLight`, a DMS bar icon for the office light |
| `photos/` | camera cards imported to the NAS on insert (`photo-import`), and darktable's month-at-a-time working copies (`photo-month`) |
| `notes/` | `note`, which edits or starts a note in `~/usr/notes` by name, or starts one with `--new` (`--focus` opens nvim in its F10 writing mode), and the float rule for the launcher's note terminal |
| `launcher/` | `actions`, a rofi menu (Mod+Ctrl+Space) of the hand-run actions above |

`internal/` holds Go packages shared between features:

- `instance`: keeps a daemon to one running copy through a locked PID file in `$XDG_RUNTIME_DIR`, which `<name> send`-style commands and `pkill --logpidfile --pidfile` can signal safely
- `niri`: asks niri for its windows and dynamic cast, and runs its actions, for `decks` and `cast-audio`; `session.bash` gives a runit service the environment of your niri session
- `rofi`: asks you to pick from a list, in rofi

## Install

```sh
./install
```

Installs the Go programs into `~/go/bin` and links every other executable into `~/.local/bin`; both need to be on `PATH`. It writes `~/.config/niri/scripts.kdl`, including every directory's `niri.kdl`, which the niri config includes; a new feature's snippet needs only a rerun. It links every directory's `services/*` into `~/n/services`, which the per-user runsvdir (see the dotfiles README) watches, starting each within five seconds; control one with `sv up|down|restart|status ~/n/services/<name>`. Then it runs each directory's own `install`, if it has one, for setup particular to that feature. Config and secrets are below.

Go programs are built at install time, so after changing one, run `./install` again. Linked scripts take effect immediately.

## Config and secrets

The `homelab/` scripts need their service URLs and some credentials, none of which go in git. Each script says what's missing if this isn't done.

**Service URLs** live in `homelab/config`, which git ignores. Copy the example and fill in each service's base URL, without a trailing slash; the scripts add the API path:

```sh
cp homelab/config.example homelab/config
```

`EBOOKFS_ADDR` and `HOMEFS_ADDR` there are the 9P addresses the ebookfs and homefs services mount.

**The office light** icon follows homefs's web address (its `HOMEFS_WEB`) and writes to its 9P address as `dms`, so its changes are `by=dms`. Both go in the plugin's own settings, the 9P one written like `HOMEFS_ADDR`. Link the plugin, then in DMS Settings → Plugins scan for it, turn it on and fill in the addresses, and add Office Light to the bar's widgets:

```sh
ln -s ~/src/scripts/homelab/officeLight ~/.config/DankMaterialShell/plugins/officeLight
```

Left click opens on/off, brightness and warmth; right click toggles the light.

**The NAS** for `photo-month` and `photo-import` is in `photos/config`, also ignored. It needs key-based ssh to the NAS, with rsync enabled there:

```sh
cp photos/config.example photos/config
```

**Video directories** the launcher's stream entry opens, and the bed page lists, are in `launcher/config`, also ignored: `cp launcher/config.example launcher/config`.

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

`stream/decks` has end-to-end tests that drive real mpv decks headlessly against fake niri, wl-paste, notify-send, rofi, OBS, MediaMTX and loginctl and a scratch plumber, so they need mpv, ffmpeg and plan9port and take about 100 s; `-short` skips them.

Languages: bash and Go, with one root `go.mod` for all Go programs.
