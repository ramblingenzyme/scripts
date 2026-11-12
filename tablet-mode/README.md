# tablet-mode

Daemon for ThinkPad X13 2-in-1 tablet mode on Linux. Watches the `Intel HID switches` input device for `SW_TABLET_MODE` events and manages screen rotation, the on-screen keyboard, and display profiles accordingly.

## What it does

- **Tablet mode**: starts `rot8` for automatic screen rotation, launches `squeekboard` as the on-screen keyboard, enables the GNOME a11y keyboard, and switches the DMS output profile to `tablet`
- **Laptop mode**: stops `rot8`, disables the on-screen keyboard, resets the display transform to normal, and switches the DMS output profile to `laptop`
- **Rotation lock**: toggled via `SIGUSR1` while in tablet mode — stops/starts `rot8` and persists the lock state across tablet mode transitions

The daemon holds a locked PID file at `$XDG_RUNTIME_DIR/tablet-mode.pid` (`internal/instance`) and refuses to start if another instance holds it. State (tablet mode + rotation lock) is written atomically to `/tmp/tablet-mode-state.json`.

## Dependencies

- [`rot8`](https://github.com/efernau/rot8) — screen rotation daemon
- `squeekboard` — on-screen keyboard
- `gsettings` — to toggle the GNOME a11y keyboard setting
- `niri` — Wayland compositor (used to reset display transform on exit)
- `dms` — DankMaterialShell

## Installation

1. Build and install the binary:
   ```sh
   ../install
   ```

2. Add a `spawn-at-startup` entry in your niri config:
   ```kdl
   spawn-at-startup "tablet-mode"
   ```

3. Link the plugin into DankMaterialShell:
   ```sh
   ln -s ~/src/scripts/tablet-mode/tabletMode ~/.config/DankMaterialShell/plugins/tabletMode
   ```

4. Add the tablet mode tile to the DMS Control Center panel config.

## Signals

| Signal | Effect |
|--------|--------|
| `SIGUSR1` | Toggle rotation lock (only active in tablet mode) |
| `SIGTERM` / `SIGINT` | Clean shutdown — kills rot8 and squeekboard, removes PID file |

## Display profiles

The daemon switches between `laptop` and `tablet` DMS output profiles on mode change. The `tablet` profile should be configured with increased scaling so that tap targets are large enough to use with a finger or stylus — bump the scale up from your normal laptop value until UI elements are comfortably tappable.

## DMS plugin

`tabletMode/` contains a [Quickshell](https://quickshell.outfoxxed.me/) plugin that displays a rotation lock toggle widget. It watches `/tmp/tablet-mode-state.json` for state changes and sends `SIGUSR1` to the daemon via `pkill --logpidfile --pidfile $XDG_RUNTIME_DIR/tablet-mode.pid`, which only signals while the daemon holds the file's lock.
