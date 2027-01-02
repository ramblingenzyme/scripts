# stream

Streaming to Kick with two mpv decks on niri's dynamic cast.

- `stream [dirs]`: pick videos in yazi, trim the video and subtitle lists in `$EDITOR`, fetch the subtitles, then run `start_stream`
- `start_stream FILE`: loads deck a, runs `start_studio`, then puts deck a on the next empty workspace, and live once OBS captures. If a deck already has videos, it asks which deck gets the new ones, replacing nothing, stops there if OBS is up, and otherwise puts the deck that had videos live
- `load_list [--queue] DECK FILE`: loads a deck with a list's videos, paused and looping, starting the deck if needed, or with `--queue` adds them to its playlist; the launcher's deck menus run it on the lists `stream` leaves in `/tmp`
- `start_studio`: opens OBS beside the Kick dashboard and chat in qutebrowser, 75% and 25%, on an empty workspace, and runs `decks listen` for as long as OBS does, so plumbed videos still reach the picker once the decks quit
- `decks/`: the two decks: load, swap live, loop, `decks title on|off|toggle`, or `t` on a deck, to show video and chapter titles over the picture (off by default; films with a `.nfo` show no chapters), `decks status` with each video's URL or path after its title, which the dotfiles' `titles.lua` mpv script looks up once it's queued, and `decks listen` for plumbed videos, which opening a deck starts. It can open a deck itself, and exits once the decks quit, or with `--while PID` once that process does, after waiting for any listener already running to stop. A deck launched while the other runs opens on its workspace
- `play [mpv args]`: plays the clipboard, a URL or path, in mpv
- `cast-audio/`: relinks the audio of the window the dynamic cast shows to the `obs-audio` sink, and back when the cast moves on or stops, so you hear it through OBS's monitor
  - relinks rather than moves streams: EasyEffects moves any stream moved off its sink straight back, but leaves links alone
  - finds the audio by the window's PID; for XWayland windows, most games, rofi asks which stream is theirs
  - keeps the window's program on air while cast: streams it opens or starts playing later, and ones WirePlumber or EasyEffects relink to their usual sink, as on a track change
  - leaves streams already on `obs-audio`, like the decks', alone
- `services/cast-audio`: runs `cast-audio` under the per-user runsvdir once niri is up; logs in `~/.local/state/cast-audio`
- `services/obs-monitor`: plays `obs-audio` through your speakers, so you hear what's on air, in place of OBS's monitoring, which runs about 10 s late; logs in `~/.local/state/obs-monitor`
- `obs-monitor`: mutes or unmutes it, leaving the stream running; also in the launcher's stream menu
- `niri.kdl`: floats the `stream-picker` terminal the launcher opens for `stream`

Needs the `stream` and `deck` mpv profiles from the dotfiles' `mpv.conf`, its `titles.lua` script for the titles, and the `obs-audio` sink from their pipewire config. In OBS, the source capturing `obs-audio.monitor` has monitoring off; `services/obs-monitor` does that job.

## Install

```sh
../install
```
