# plumbing

A [plan9port](https://9fans.github.io/plan9port/) plumber setup for niri: highlight or copy some text, press a key, and it opens in the right program. URLs go to mpv or firefox, file paths to zathura, epy or feh, directories to a terminal. While streaming or with a deck open, video URLs go to a deck picker instead (`decks listen` in `../stream`, which holds the plumber's `video` port).

- `plumbing`: the plumber's rules
- `install`: links the rules to `~/lib/plumbing` and restarts the `plumb-selection` service; run by the repo's `install`
- `niri.kdl`: starts the plumber, sets `NAMESPACE`, binds Mod+O and Mod+MouseMiddle
- `plumb-selection/`: the daemon that decides which selection a keypress plumbs
- `services/plumb-selection`: runs the daemon under the per-user runsvdir, for as long as your niri session lasts

## Install

```sh
../install
```

The plumber reads its rules at startup. After editing them:

```sh
9p write plumb/rules < ~/lib/plumbing
```

## plumb-selection

Sends whichever Wayland selection changed last to the plumber: the highlighted text (primary selection) or the clipboard. One key plumbs what you just highlighted *or* the link you just right-click copied.

- `plumb-selection`: runs the daemon, refusing to start if one is already running
- `plumb-selection send`: plumbs the newest selection, by sending `SIGUSR1` to the daemon

### Why a daemon

Wayland doesn't say which selection changed last, and neither selection clears when its highlight goes away. Preferring primary whenever it's non-empty plumbs stale text after a right-click "Copy Link"; preferring the clipboard ignores highlights.

The daemon runs one `wl-paste --watch` per selection and remembers which changed most recently. Watchers that exit are restarted. Each watcher's first report after a (re)start is compared against the last hash seen for that selection, so a change made while a watcher was down still counts.

Only real data counts as a change: a cleared selection, or one a password manager marks sensitive, never becomes the one that's plumbed.

Relative paths resolve against the focused window: the cwd of the foreground job in a terminal (the shell after a `cd`, or what it started), otherwise of the window's own process. Absolute paths ignore it.

The PID file is `$XDG_RUNTIME_DIR/plumb-selection.pid`. Text that matches no plumbing rule, or a selection with no text, raises a notification and is logged to `~/.local/state/plumb-selection/current`. After changing the code, run `../install` again; it restarts the service onto the new binary.

## Dependencies

- plan9port, at `/usr/lib/plan9`
- `wl-paste` from wl-clipboard 2.2+ (for `$CLIPBOARD_STATE`)
- the programs the rules open: mpv (with yt-dlp), firefox, zathura, epy, feh, alacritty
