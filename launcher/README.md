# launcher

`actions` is a rofi menu (Mod+Ctrl+Space) of the repo's hand-run actions, a submenu per feature:

- **decks**, only while streaming (OBS up from start_studio, or a deck open): per deck go live, load or queue the clipboard, reload the list of a past `stream` (the ones still in `/tmp`), next, previous, jump to or remove an entry, clear, loop; then swap and status
- **notes**: the notes in `~/usr/notes`, most recently changed first, opened in a floating terminal in nvim's writing mode. Type a name and press Enter to start one, or Ctrl+Enter when it's part of an existing note's name
- **photos**: get or clear a month, listing what's on the NAS or fetched locally; push exports; back up
- **stream**: mute or unmute the obs monitor; pick videos and start a stream, or open just OBS and chat, where plumbed videos can open a deck while OBS is up
- **adguard**: pause, resume, status

Actions run detached and report by notification, staying quiet when they succeed without output. Escape goes back a level and quits from the top; Ctrl+G quits from anywhere.

To add an action, add an `entry` line to its feature's `menu_` function in `actions`. A new feature gets its own `menu_` function and an entry in `menu_top`.

- `actions`: the menu, in rofi's script mode
- `config.example`: `STREAM_DIRS`, the directories the stream entry opens; copy to `config` (gitignored)
- `niri.kdl`: binds Mod+Ctrl+Space, with Escape remapped to go back instead of quitting

## Install

```sh
../install
cp config.example config   # then list your video directories
```
