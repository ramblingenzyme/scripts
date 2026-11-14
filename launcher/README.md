# launcher

`actions`, a rofi menu (Mod+Ctrl+Space) of the repo's hand-run actions, one submenu per feature: adguard (pause, resume, status), photos (get or clear a month, push exports, back up) and stream (start). Month pickers list what's actually on the NAS, or fetched locally. Actions run detached and report by notification. Escape goes back up a level, and quits from the top; Ctrl+G quits from anywhere.

To add one, add an `entry` line to that feature's `menu_` function in `actions`; a new feature gets its own `menu_` function and an entry in `menu_top`.

| File | |
|---|---|
| `actions` | the menu, in rofi's script mode |
| `config.example` | `STREAM_DIRS`, the directories the stream entry opens; copy to `config` (gitignored) |
| `niri.kdl` | binds Mod+Ctrl+Space, with Escape remapped so it goes back instead of quitting |

## Install

```sh
../install
cp config.example config   # then list your video directories
```
