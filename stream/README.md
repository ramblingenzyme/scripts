# stream

Streaming with two mpv decks, a and b, swapped on niri's dynamic cast.

## Starting a stream

- `stream [dirs]`: pick videos in yazi, fetch their subtitles, then start the stream with them
- `start_stream FILE`: the same from a list of videos, one per line. Adds to decks already in use rather than replacing them
- `start_studio`: just OBS, the Kick dashboard and chat, with the bed page for as long as OBS is open

## While it's up

- `decks`: load, queue, swap and end the stream; `decks --help` has the commands
- the bed page, `http://<this machine>:8890/`: watch and run the stream from another machine. It has no password: anyone on the home network can use it, but it only queues web links and videos in the launcher's `STREAM_DIRS`
- `obs-monitor`: mute or unmute what you hear of the stream, leaving the stream alone
- `load_list [--queue] DECK FILE`: put a list of videos on a deck
- `play [mpv args]`: play the clipboard, a URL or path, in a plain mpv

## Behind it

- `cast-audio/`: sends the cast window's audio to the `obs-audio` sink while it's on air. For XWayland windows, most games, rofi asks which audio is theirs
- `services/obs-monitor`: plays `obs-audio` through your speakers, as OBS's own monitoring runs about 10 s late
- `obs-control/`: the OBS plugin `decks end-after` checks and stops the stream through
- MediaMTX: plays OBS's recording output to the bed page, about 0.2 s behind. `decks` runs it while OBS is open

Logs are in `~/.local/state/cast-audio`, `~/.local/state/obs-monitor` and `$XDG_RUNTIME_DIR/mediamtx.log`.

## Install

```sh
sudo xbps-install obs-devel simde
../install
```

This builds the OBS plugin and downloads MediaMTX, at the version pinned in `install`. Restart OBS to load the plugin, and rerun it after a major OBS upgrade.

It needs these from the dotfiles: the `stream` and `deck` profiles in `mpv.conf`, the `titles.lua` and `prefetch` mpv scripts, and the `obs-audio` sink in the pipewire config.

In OBS:

- turn monitoring off on the source capturing `obs-audio.monitor`; `services/obs-monitor` does that job
- for the bed page's picture, set recording to Custom Output (FFmpeg), to the URL `rtsp://127.0.0.1:8554/live`, as H.264 without B-frames and Opus, and turn on "Automatically record when streaming"
