# stream

Streaming to Kick with two mpv decks on niri's dynamic cast.

| File | |
|---|---|
| `stream [dirs]` | picks videos in yazi, trims the list and the subtitle list in `$EDITOR`, fetches subtitles, then runs `start_stream` |
| `start_stream FILE WORKSPACE` | loads deck a, starts `decks listen`, OBS and the Kick dashboard and chat, and puts deck a live once OBS captures |
| `decks/` | the two decks: load, swap live, loop, and `decks listen` for plumbed videos |
| `play [mpv args]` | plays the clipboard (a URL or path) in mpv |
| `niri.kdl` | floats the `stream-picker` terminal the launcher opens for `stream` |

Needs the `stream` and `deck` mpv profiles from the dotfiles' `mpv.conf`.

## Install

```sh
../install
```

Then add to the end of the niri config:

```kdl
include "/home/ramb/src/scripts/stream/niri.kdl"
```
