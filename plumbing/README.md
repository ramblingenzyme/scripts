# plumbing

A [plan9port](https://9fans.github.io/plan9port/) plumber setup for niri: highlight or copy some text, press a key, and it opens in the right program. URLs go to mpv or firefox, file paths to zathura, epy or feh. While streaming, video URLs go to a deck picker instead (`decks listen` in `../stream`, which holds the plumber's `video` port).

| File | |
|---|---|
| `plumbing` | the plumber's rules |
| `install` | links the rules to `~/lib/plumbing`; run by the repo's `install` |
| `niri.kdl` | starts the plumber and the selection daemon, sets `NAMESPACE`, binds Mod+O and Mod+MouseMiddle |
| `plumb-selection/` | the daemon that decides which selection a keypress plumbs |

## Install

```sh
../install
```

Then add to the end of the niri config:

```kdl
include "/home/ramb/src/scripts/plumbing/niri.kdl"
```

The plumber reads its rules at startup. After editing them:

```sh
9p write plumb/rules < ~/lib/plumbing
```

## plumb-selection

Sends whichever Wayland selection changed last to the plumber: the highlighted text (primary selection) or the clipboard. One key plumbs what you just highlighted *or* the link you just right-click copied.

| Command | Effect |
|---|---|
| `plumb-selection` | Run the daemon. Refuses to start if one is already running |
| `plumb-selection send` | Plumb the newest selection (sends `SIGUSR1` to the daemon) |

### Why a daemon

Wayland doesn't say which selection changed last, and neither selection clears when its highlight goes away. Preferring primary whenever it's non-empty plumbs stale text after a right-click "Copy Link"; preferring the clipboard ignores highlights.

The daemon runs one `wl-paste --watch` per selection and remembers which changed most recently. Watchers that exit are restarted. Each watcher's first report after a (re)start is compared against the last hash seen for that selection, so a change made while a watcher was down still counts.

Only real data counts as a change: a cleared selection, or one a password manager marks sensitive, never becomes the one that's plumbed.

The PID file is `$XDG_RUNTIME_DIR/plumb-selection.pid`. Text that matches no plumbing rule is logged to the daemon's stderr and otherwise dropped. After changing the code, run `../install` again and restart the daemon; the running binary doesn't follow the source.

## Dependencies

- plan9port, at `/usr/lib/plan9`
- `wl-paste` from wl-clipboard 2.2+ (for `$CLIPBOARD_STATE`)
- the programs the rules open: mpv (with yt-dlp), firefox, zathura, epy, foot, feh
