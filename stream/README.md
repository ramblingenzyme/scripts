# stream

Streaming to Kick with two mpv decks on niri's dynamic cast.

| File | |
|---|---|
| `stream [dirs]` | picks videos in yazi, trims the list and the subtitle list in `$EDITOR`, fetches subtitles, then runs `start_stream` |
| `start_stream FILE` | loads deck a, starts `decks listen`, OBS and the Kick dashboard and chat in qutebrowser, then moves OBS and the browser to one empty workspace, side by side at 75% and 25%, and deck a to another, and puts it live once OBS captures |
| `decks/` | the two decks: load, swap live, loop, and `decks listen` for plumbed videos; a deck launched while the other runs opens on the other's workspace. |
| `play [mpv args]` | plays the clipboard (a URL or path) in mpv |
| `cast-audio/` | follows niri's cast: the window the dynamic cast shows has its audio moved to the `obs-audio` sink, and moved back when the cast changes or stops. Found by the window's PID; for XWayland windows (most games) rofi asks which stream is theirs. Streams already on `obs-audio`, like the decks', are left alone |
| `services/cast-audio` | runs `cast-audio` under the per-user runsvdir, once your niri session is up; logs in `~/.local/state/cast-audio` |
| `niri.kdl` | floats the `stream-picker` terminal the launcher opens for `stream` |

Needs the `stream` and `deck` mpv profiles from the dotfiles' `mpv.conf`, and the `obs-audio` sink from their pipewire config.

## Install

```sh
../install
```
