# launcher

`actions`, a rofi menu (Mod+Ctrl+Space) of the repo's hand-run actions, a submenu per feature with several: adguard (pause, resume, status), notes (each in `~/usr/notes`, opened in a floating terminal in nvim's writing mode; typing a name and pressing Enter starts a note by that name, Ctrl+Enter when it's part of an existing note's name), photos (get or clear a month, push exports, back up) and, only while a stream's decks are open, decks (swap, status, and per deck: go live, load or queue the clipboard, next, previous, jump to or remove an entry, clear, loop); stream starts a stream directly. Month pickers list what's actually on the NAS, or fetched locally. Actions run detached and report by notification; one that succeeds without output stays quiet. Escape goes back up a level, and quits from the top; Ctrl+G quits from anywhere.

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
