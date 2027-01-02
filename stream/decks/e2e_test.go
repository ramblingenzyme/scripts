package main

// End-to-end checks for decks against real headless mpv decks.
//
// decks is built from this package and driven only from outside, as its own process, so killing
// it and its exit codes are tested too. The tests watch the decks through mpv's IPC with decks'
// own client (mpv.go), but never call decks' commands directly.
//
// Safe to run while live: decks get their own runtime dir and plumber namespace, and niri, wl-paste,
// notify-send, rofi, yt-dlp, loginctl, pkill, dbus-send, mediamtx and mpv are fakes on PATH (the mpv fake
// runs the real one without video or audio output), so the real cast, clipboard and plumber are never
// touched, and nothing hibernates. Needs mpv, ffmpeg and plan9port; skipped with -short.

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	neturl "net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/ramblingenzyme/scripts/internal/instance"
)

const fakeNiri = `#!/bin/sh
echo "$*" >> "$NIRI_LOG"
[ -z "$NIRI_BROKEN" ] || exit 1
case "$*" in
*set-dynamic-cast-window*)
  printf '{"Window": {"id": %s}}' "$5" > "$NIRI_CAST" ;;
*casts*)
  if [ -f "$NIRI_CAST" ]; then
    printf '[{"stream_id": 1, "target": %s, "is_dynamic_target": true, "is_active": true}]\n' "$(cat "$NIRI_CAST")"
  else
    echo '[]'
  fi ;;
*workspaces*)
  echo '[{"id": 7, "idx": 3}]' ;;
*windows*)
  printf '['
  sep=''
  for deck in a b; do
    pid=$(pgrep -n -f "$XDG_RUNTIME_DIR/mpv-deck-$deck.sock") || continue
    [ $deck = a ] && id=1 || id=2
    printf '%s{"id": %s, "pid": %s, "workspace_id": 7}' "$sep" $id $pid
    sep=,
  done
  echo ']' ;;
esac
`

// Like wl-paste, it fails when there's nothing to paste.
const fakeWlPaste = `#!/bin/sh
[ -n "$CLIPBOARD" ] || { echo "Nothing is copied" >&2; exit 1; }
printf "%s" "$CLIPBOARD"
`
const fakeMPV = "#!/bin/sh\nexec %s --vo=null --ao=null \"$@\"\n"

// The rofi fake logs the labels it was shown and answers with the next line of $ROFI_PICKS; an empty
// line is Escape.
const fakeRofi = `#!/bin/sh
cat > "$ROFI_LOG"
pick=$(head -n 1 "$ROFI_PICKS")
sed -i 1d "$ROFI_PICKS"
[ -n "$pick" ] || exit 1
echo "$pick"
`

// The yt-dlp fake names a video after its URL, fails for one containing "broken", and is slow for one
// containing "slow", mpv's own call to open it included.
const fakeYtDlp = `#!/bin/sh
for url; do :; done
case "$*" in *" -J "*) echo "$url" >> "$YT_DLP_LOG" ;; esac
case "$url" in *broken*) exit 1 ;; *slow*) sleep 2 ;; esac
echo "Title of $url"
`

// logCall stands in for a program that must never really run here, such as loginctl.
const logCall = `#!/bin/sh
echo "${0##*/} $*" >> "$CALL_LOG"
`

// The dbus-send fake is logind's answer to whether it can hibernate.
const fakeDBusSend = `#!/bin/sh
echo "   $CAN_HIBERNATE"
`

// The mediamtx fake only runs, leaving its PID.
const fakeMediaMTX = `#!/bin/sh
echo $$ >> "$XDG_RUNTIME_DIR/mediamtx.pids"
exec sleep 100
`

const plan9 = "/usr/lib/plan9/bin/"

var decksPath, videos, niriLog, niriCast, rofiLog, rofiPicks, callLog string

func TestMain(m *testing.M) {
	flag.Parse()
	if testing.Short() {
		fmt.Println("skipping decks end-to-end tests in -short mode")
		os.Exit(0)
	}
	os.Exit(runE2E(m))
}

func runE2E(m *testing.M) int {
	scratch, err := os.MkdirTemp("", "test_decks-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer os.RemoveAll(scratch)
	if err := setup(scratch); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	stopPlumber, err := startPlumber(scratch)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer stopPlumber()
	defer stopListener()
	defer quitDecks()
	return m.Run()
}

// --- tests ---

func TestLoadAndQueue(t *testing.T) {
	fresh(t)
	t.Chdir(videos)
	runDecks(t, "load", "a", "clip1.mp4")
	assertNames(t, "a", "clip1.mp4")
	assert(t, prop[bool](t, "a", "pause"), "loaded paused")
	assert(t, prop[[]entry](t, "a", "playlist")[0].Filename == video("clip1.mp4"), "relative path made absolute")

	t.Setenv("CLIPBOARD", "clip2.mp4\n\n"+videos+"/clip3.mp4\n")
	runDecks(t, "queue", "a")
	assertNames(t, "a", "clip1.mp4", "clip2.mp4", "clip3.mp4") // one video per clipboard line, blanks skipped

	assert(t, strings.Contains(failDecks(t, "queue", "a", "clip4.mp4", "nope.mp4"), "no such file"), "bad path rejected")
	assert(t, len(names(t, "a")) == 3, "a bad path aborts before anything is queued")
	assert(t, strings.Contains(failDecks(t, "queue", "a", ""), "empty video path"), "empty path not taken as the working directory")

	t.Setenv("CLIPBOARD", "  \n")
	assertEqual(t, failDecks(t, "load", "a"), "no text on the clipboard")
	t.Setenv("CLIPBOARD", "")
	assertEqual(t, failDecks(t, "load", "a"), "no text on the clipboard") // wl-paste's own exit 1
}

func TestQueueLaunchesDeck(t *testing.T) {
	fresh(t)
	runDecks(t, "queue", "b", video("clip1.mp4"), video("clip2.mp4"))
	assertNames(t, "b", "clip1.mp4", "clip2.mp4")
	assertEqual(t, prop[int](t, "b", "playlist-pos"), 0) // first video loaded, not just listed
	assert(t, prop[bool](t, "b", "pause"), "queued paused")
}

func TestLiveDeckGuard(t *testing.T) {
	fresh(t)
	runDecks(t, "load", "a", video("clip1.mp4"))
	runDecks(t, "live", "a")
	assert(t, strings.Contains(failDecks(t, "load", "a", video("clip2.mp4")), "is live"), "live deck can't be loaded")
	runDecks(t, "queue", "a", video("clip2.mp4"))
	assertNames(t, "a", "clip1.mp4", "clip2.mp4") // queue on the live deck is allowed
}

func TestNoLiveDeck(t *testing.T) {
	fresh(t)
	assert(t, strings.Contains(failDecks(t, "swap"), "no deck is live"), "swap needs a live deck")
	assert(t, strings.Contains(failDecks(t, "swap-after"), "no deck is live"), "swap-after needs a live deck")
}

func TestCastElsewhere(t *testing.T) {
	fresh(t)
	runDecks(t, "load", "a", video("clip1.mp4"))
	runDecks(t, "live", "a")
	assertEqual(t, onAir(t), "a")
	for _, target := range []string{`{"Window": {"id": 999}}`, `"Nothing"`, `{"Output": {"name": "DP-1"}}`} {
		if err := os.WriteFile(niriCast, []byte(target), 0o644); err != nil {
			t.Fatal(err)
		}
		assert(t, onAir(t) == "", "cast on "+target+" means no deck is live")
	}
	os.Remove(niriCast)
	assert(t, onAir(t) == "", "no capture, no live deck")
	runDecks(t, "load", "a", video("clip2.mp4")) // not on air, so the live guard lets it through
}

func TestFirstLiveFadesInOnly(t *testing.T) {
	fresh(t)
	runDecks(t, "load", "a", video("long.mp4"))
	levels := sampleBrightness(t, "a", func() { runDecks(t, "live", "a") })
	assert(t, slices.Min(levels) < -50 && levels[len(levels)-1] == 0, "fades up from black")
	levels = sampleBrightness(t, "a", func() { runDecks(t, "live", "a") })
	assert(t, slices.Min(levels) == 0, "re-living the live deck doesn't dip")
}

func TestSwapFadesAndRewinds(t *testing.T) {
	fresh(t)
	runDecks(t, "load", "a", video("long.mp4"))
	runDecks(t, "load", "b", video("long.mp4"))
	send(t, "a", "set_property", "volume", 80)
	send(t, "b", "set_property", "volume", 60)
	runDecks(t, "live", "a")
	waitUntil(t, func() bool { return prop[float64](t, "a", "time-pos") > 1 })

	position := prop[float64](t, "a", "time-pos")
	began := time.Now()
	levels := sampleBrightness(t, "a", func() { runDecks(t, "swap") })
	took := time.Since(began)

	assert(t, took < 1200*time.Millisecond, fmt.Sprintf("swap took %v", took))
	assert(t, slices.Min(levels) == -100, "outgoing deck dips to black")
	assertEqual(t, onAir(t), "b")
	assert(t, !prop[bool](t, "b", "pause") && prop[bool](t, "a", "pause"), "live deck plays, the other pauses")
	assert(t, prop[float64](t, "a", "brightness") == 0 && prop[float64](t, "b", "brightness") == 0, "both decks at full brightness")
	assertEqual(t, [2]float64{math.Round(prop[float64](t, "a", "volume")), math.Round(prop[float64](t, "b", "volume"))},
		[2]float64{80, 60}) // each deck keeps its own volume
	assert(t, math.Abs(prop[float64](t, "a", "time-pos")-position) < 0.15, "rewind replays what went out faded")
	assert(t, strings.Contains(niriCalls(t), "set-dynamic-cast-window --id 2"), "cast moved to deck b")
}

func TestSwapFromHeldDeckSkipsRewind(t *testing.T) {
	fresh(t)
	runDecks(t, "load", "a", video("clip1.mp4"))
	runDecks(t, "load", "b", video("long.mp4"))
	runDecks(t, "live", "a")
	waitUntil(t, func() bool { return prop[bool](t, "a", "eof-reached") })
	heldAt := prop[float64](t, "a", "time-pos")
	runDecks(t, "swap")
	assert(t, math.Abs(prop[float64](t, "a", "time-pos")-heldAt) < 0.05, "a deck on its last frame faded a still; no rewind")
}

func TestSwapAfter(t *testing.T) {
	fresh(t)
	// A third entry, so restoring keep-open too early (mpv then advances on its own, and decks
	// advances again) shows up as landing on entry 3.
	runDecks(t, "load", "a", video("clip1.mp4"), video("long.mp4"), video("clip2.mp4"))
	runDecks(t, "load", "b", video("long.mp4"))
	runDecks(t, "live", "a")
	stop := recordEvents(t, "a")
	runDecks(t, "swap-after") // returns once clip1 (1 s) ends
	events := stop()
	assertEqual(t, onAir(t), "b")
	assertEqual(t, prop[int](t, "a", "playlist-pos"), 1)
	assert(t, prop[bool](t, "a", "pause"), "off-air deck paused")
	assertEqual(t, raw(t, "a", "keep-open"), "true")
	// A rewind would seek the finished video, so before it's left for the next one.
	if i := slices.Index(events, "end-file"); i >= 0 {
		events = events[:i]
	}
	assert(t, !slices.Contains(events, "seek"), "a finished video is never rewound")
	time.Sleep(300 * time.Millisecond)
	assert(t, prop[float64](t, "a", "time-pos") < 0.1, "next video cued at its start, not playing off air")
}

func TestSwapAfterCancel(t *testing.T) {
	fresh(t)
	runDecks(t, "load", "a", video("long.mp4"))
	runDecks(t, "live", "a")
	waiting, _ := startDecks(t, "swap-after")
	waitUntil(t, func() bool { return raw(t, "a", "keep-open") == `"always"` })
	waiting.Process.Signal(syscall.SIGTERM)
	waitExit(t, waiting)
	assertEqual(t, raw(t, "a", "keep-open"), "true")
	assertEqual(t, onAir(t), "a")
}

func TestSwapAfterAfterManualSwap(t *testing.T) {
	fresh(t)
	runDecks(t, "load", "a", video("clip1.mp4"))
	runDecks(t, "load", "b", video("long.mp4"))
	runDecks(t, "live", "a")
	waiting, _ := startDecks(t, "swap-after")
	waitUntil(t, func() bool { return raw(t, "a", "keep-open") == `"always"` })
	runDecks(t, "swap")
	assertEqual(t, waitExit(t, waiting), 0) // without waiting for the deck now off air to end
	assertEqual(t, raw(t, "a", "keep-open"), "true")
	assertEqual(t, onAir(t), "b") // a deck swapped away by hand isn't swapped again
}

func TestSwapAfterDeckClosed(t *testing.T) {
	fresh(t)
	runDecks(t, "load", "a", video("long.mp4"))
	runDecks(t, "live", "a")
	waiting, stderr := startDecks(t, "swap-after")
	waitUntil(t, func() bool { return raw(t, "a", "keep-open") == `"always"` })
	send(t, "a", "quit")
	code := waitExit(t, waiting)
	assert(t, code == 1 && strings.Contains(stderr.String(), "deck a closed"), fmt.Sprintf("exit %d: %s", code, stderr))
}

func TestEndAfter(t *testing.T) {
	fresh(t)
	obs := startOBS(t, true)
	runDecks(t, "load", "a", video("clip1.mp4"), video("long.mp4"))
	runDecks(t, "title", "on")
	runDecks(t, "live", "a")
	ending, stderr := startDecks(t, "end-after", "--hibernate")
	waitUntil(t, func() bool { return prop[float64](t, "a", "contrast") == -100 }) // set once the fade is done
	assertEqual(t, prop[float64](t, "a", "brightness"), -100)
	assertEqual(t, prop[float64](t, "a", "volume"), 0)
	assertEqual(t, prop[int](t, "a", "osd-level"), 0) // or the title stays lit on the black
	blackSince := time.Now()
	ending.Process.Signal(syscall.SIGHUP) // the terminal closing
	time.Sleep(blackHold - 2*time.Second)
	assert(t, obs.live.Load(), "the stream stays up while viewers catch up")
	assertEqual(t, calls(), "")
	code := waitExit(t, ending)
	assert(t, code == 0, fmt.Sprintf("exit %d: %s", code, stderr))
	assert(t, time.Since(blackSince) > blackHold-time.Second, "black is held")
	assert(t, !obs.live.Load(), "the stream is stopped")
	assertEqual(t, calls(), "loginctl hibernate\n")
	assertEqual(t, prop[float64](t, "a", "brightness"), 0)
	assertEqual(t, prop[float64](t, "a", "contrast"), 0)
	assertEqual(t, prop[float64](t, "a", "volume"), 100)
	assertEqual(t, prop[int](t, "a", "osd-level"), 1)
	assertEqual(t, raw(t, "a", "keep-open"), "true")
	assertEqual(t, prop[int](t, "a", "playlist-pos"), 1)
	assert(t, prop[bool](t, "a", "pause"), "the next video waits, paused")
}

// The worst night: the deck dies, and OBS won't stop.
func TestEndAfterDeckClosedAndOBSStuck(t *testing.T) {
	fresh(t)
	startOBS(t, false)
	runDecks(t, "load", "a", video("long.mp4"))
	runDecks(t, "live", "a")
	ending, _ := startDecks(t, "end-after", "--hibernate")
	waitUntil(t, func() bool { return raw(t, "a", "keep-open") == `"always"` })
	send(t, "a", "quit")
	time.Sleep(blackHold + stopTimeout - 2*time.Second)
	assertEqual(t, calls(), "") // OBS gets its time to stop
	waitExit(t, ending)
	assertEqual(t, calls(), "pkill -KILL -x obs\nloginctl hibernate\n")
}

func TestEndAfterFollowsSwap(t *testing.T) {
	fresh(t)
	obs := startOBS(t, true)
	runDecks(t, "load", "a", video("long.mp4"))
	runDecks(t, "load", "b", video("clip1.mp4"))
	runDecks(t, "live", "a")
	ending, _ := startDecks(t, "end-after")
	waitUntil(t, func() bool { return raw(t, "a", "keep-open") == `"always"` })
	runDecks(t, "swap")
	waitUntil(t, func() bool { return prop[float64](t, "b", "brightness") == -100 && prop[bool](t, "b", "eof-reached") })
	assertEqual(t, raw(t, "a", "keep-open"), "true")
	assertEqual(t, prop[float64](t, "a", "brightness"), 0)

	// Called off during the black, everything comes back and the stream stays up.
	runDecks(t, "end-after", "--cancel")
	assertEqual(t, waitExit(t, ending), 0)
	assertEqual(t, prop[float64](t, "b", "brightness"), 0)
	assertEqual(t, prop[float64](t, "b", "volume"), 100)
	assertEqual(t, raw(t, "b", "keep-open"), "true")
	assert(t, obs.live.Load(), "a cancelled end leaves the stream up")
	assertEqual(t, calls(), "")
}

func TestEndAfterPlaylist(t *testing.T) {
	fresh(t)
	obs := startOBS(t, true)
	runDecks(t, "load", "a", video("clip1.mp4"), video("clip2.mp4"), video("clip3.mp4"))
	runDecks(t, "loop", "a", "on")
	runDecks(t, "live", "a")
	ending, stderr := startDecks(t, "end-after", "--playlist")
	waitUntil(t, func() bool { return !looping(t, "a") })
	waitUntil(t, func() bool { return prop[float64](t, "a", "brightness") < 0 })
	assertEqual(t, prop[int](t, "a", "playlist-pos"), 2)
	time.Sleep(blackHold - 2*time.Second)
	code := waitExit(t, ending)
	assert(t, code == 0, fmt.Sprintf("exit %d: %s", code, stderr))
	assert(t, !obs.live.Load(), "the stream is stopped")
	assert(t, looping(t, "a"), "it loops again")
	waitUntil(t, func() bool { return prop[int](t, "a", "playlist-pos") == 0 })
	assert(t, prop[bool](t, "a", "pause"), "the top of the playlist waits, paused")
}

// A dead link last leaves mpv idle, with no last frame to reach.
func TestEndAfterPlaylistDeadLink(t *testing.T) {
	fresh(t)
	startOBS(t, true)
	runDecks(t, "load", "a", video("clip1.mp4"), "https://youtube.com/watch?v=broken")
	runDecks(t, "live", "a")
	ending, _ := startDecks(t, "end-after", "--playlist")
	waitUntil(t, func() bool { return prop[bool](t, "a", "idle-active") })
	waitUntil(t, func() bool { return prop[float64](t, "a", "brightness") < 0 })
	runDecks(t, "end-after", "--cancel")
	waitExit(t, ending)
	assert(t, strings.Contains(failDecks(t, "end-after"), "nothing playing"), "needs something to wait for")
}

func TestEndAfterPlaylistFollowsSwapAndCancels(t *testing.T) {
	fresh(t)
	startOBS(t, true)
	for _, deck := range decks {
		runDecks(t, "load", deck, video("long.mp4"))
		runDecks(t, "loop", deck, "on")
	}
	runDecks(t, "live", "a")
	ending, _ := startDecks(t, "end-after", "--playlist")
	waitUntil(t, func() bool { return !looping(t, "a") })
	assert(t, looping(t, "b"), "only the live deck stops looping")
	runDecks(t, "swap")
	waitUntil(t, func() bool { return looping(t, "a") && !looping(t, "b") })
	runDecks(t, "end-after", "--cancel")
	assertEqual(t, waitExit(t, ending), 0)
	assert(t, looping(t, "b"), "called off, it loops again")
}

func TestEndAfterCancelWhileWaiting(t *testing.T) {
	fresh(t)
	startOBS(t, true)
	runDecks(t, "load", "a", video("long.mp4"))
	runDecks(t, "live", "a")
	assert(t, strings.Contains(failDecks(t, "end-after", "--cancel"), "nothing is waiting"), "nothing to cancel")
	ending, _ := startDecks(t, "end-after")
	waitUntil(t, func() bool { return raw(t, "a", "keep-open") == `"always"` })
	assert(t, strings.Contains(failDecks(t, "swap-after"), "is waiting"), "one waits at a time")
	runDecks(t, "end-after", "--cancel")
	assertEqual(t, waitExit(t, ending), 0)
	assertEqual(t, raw(t, "a", "keep-open"), "true")
}

func TestEndAfterChecksFirst(t *testing.T) {
	fresh(t)
	assert(t, strings.Contains(failDecks(t, "end-after"), "no deck is live"), "needs a live deck")
	runDecks(t, "load", "a", video("long.mp4"))
	runDecks(t, "live", "a")
	assert(t, strings.Contains(failDecks(t, "end-after"), "can't reach OBS"), "needs the plugin")
	obs := startOBS(t, true)
	obs.live.Store(false)
	assert(t, strings.Contains(failDecks(t, "end-after"), "isn't streaming"), "needs the stream up")
	obs.live.Store(true)
	t.Setenv("CAN_HIBERNATE", "challenge")
	assert(t, strings.Contains(failDecks(t, "end-after", "--hibernate"), "can't hibernate"), "needs no password")
	assertEqual(t, raw(t, "a", "keep-open"), "true")
}

func TestLoop(t *testing.T) {
	fresh(t)
	// swap-after is what steps an off-air deck past its finished video, so it's what wraps a loop.
	runDecks(t, "load", "a", video("clip1.mp4"), video("clip2.mp4"))
	runDecks(t, "load", "b", video("long.mp4"))
	runDecks(t, "loop", "a", "on")
	assertEqual(t, raw(t, "a", "loop-playlist"), `"inf"`)
	assert(t, strings.HasSuffix(lines(runDecks(t, "status"))[0], " loop"), "status shows the loop")
	runDecks(t, "jump", "a", "2")
	runDecks(t, "live", "a")
	runDecks(t, "swap-after")
	waitUntil(t, func() bool { return prop[int](t, "a", "playlist-pos") == 0 })
	assert(t, prop[bool](t, "a", "pause"), "looping wraps to the first entry, paused")

	runDecks(t, "loop", "a", "off")
	runDecks(t, "jump", "a", "2")
	runDecks(t, "live", "a")
	runDecks(t, "swap-after")
	time.Sleep(300 * time.Millisecond)
	assertEqual(t, prop[int](t, "a", "playlist-pos"), 1) // without looping the last entry stays
}

func TestPlaylistControls(t *testing.T) {
	fresh(t)
	runDecks(t, "load", "a", video("clip1.mp4"), video("clip2.mp4"), video("clip3.mp4"), video("clip4.mp4"))
	runDecks(t, "move", "a", "2", "4")
	assertNames(t, "a", "clip1.mp4", "clip3.mp4", "clip4.mp4", "clip2.mp4")
	runDecks(t, "move", "a", "4", "2")
	assertNames(t, "a", "clip1.mp4", "clip2.mp4", "clip3.mp4", "clip4.mp4")
	assert(t, strings.Contains(failDecks(t, "jump", "a", "9"), "no entry 9"), "jump past the end")
	assert(t, strings.Contains(failDecks(t, "jump", "a", "0"), "no entry 0"), "entries start at 1")
	assert(t, strings.HasPrefix(failDecks(t, "jump", "a", "x"), "Two mpv decks"), "non-number shows usage")

	// The state swap-after leaves an off-air deck in: held on a non-final entry's last frame.
	// Moving from there must not start it playing.
	send(t, "a", "set_property", "keep-open", "always")
	send(t, "a", "set_property", "pause", false)
	waitUntil(t, func() bool { return prop[bool](t, "a", "eof-reached") })
	send(t, "a", "set_property", "keep-open", "yes")
	runDecks(t, "jump", "a", "3")
	waitUntil(t, func() bool { return prop[int](t, "a", "playlist-pos") == 2 })
	time.Sleep(300 * time.Millisecond)
	assert(t, prop[bool](t, "a", "pause"), "jump stays paused")
	runDecks(t, "prev", "a")
	waitUntil(t, func() bool { return prop[int](t, "a", "playlist-pos") == 1 })
	assert(t, prop[bool](t, "a", "pause"), "prev stays paused")

	runDecks(t, "live", "a")
	assert(t, strings.Contains(failDecks(t, "remove", "a", "2"), "on air"), "the entry on air can't be removed")
	runDecks(t, "remove", "a", "4")
	assertNames(t, "a", "clip1.mp4", "clip2.mp4", "clip3.mp4")
}

// A deck that has run out is paused by mpv. On air, moving it on has to play; off air it must not.
func TestNextFromRunOutDeck(t *testing.T) {
	fresh(t)
	runDecks(t, "load", "a", video("clip1.mp4"))
	runDecks(t, "load", "b", video("clip1.mp4"))
	runDecks(t, "live", "a")
	send(t, "b", "set_property", "pause", false)
	for _, deck := range decks {
		waitUntil(t, func() bool { return prop[bool](t, deck, "eof-reached") })
		runDecks(t, "queue", deck, video("long.mp4"))
		if prop[int](t, deck, "playlist-pos") == 0 {
			runDecks(t, "next", deck)
		}
		waitUntil(t, func() bool { return prop[int](t, deck, "playlist-pos") == 1 })
	}
	time.Sleep(300 * time.Millisecond)
	assert(t, !prop[bool](t, "a", "pause"), "on air it plays")
	assert(t, prop[bool](t, "b", "pause"), "off air it waits")
}

func TestClear(t *testing.T) {
	fresh(t)
	runDecks(t, "load", "a", video("clip1.mp4"), video("clip2.mp4"), video("clip3.mp4"))
	runDecks(t, "live", "a")
	runDecks(t, "jump", "a", "2")
	runDecks(t, "clear", "a")
	assertNames(t, "a", "clip2.mp4")
	assert(t, prop[[]entry](t, "a", "playlist")[0].Current, "keeps only what's playing")
}

func TestTitles(t *testing.T) {
	fresh(t)
	runDecks(t, "load", "a", video("clip1.mp4"))
	waitUntil(t, func() bool { return title(t, "a") == "deck a · clip1.mp4" })
	runDecks(t, "remove", "a", "1")
	waitUntil(t, func() bool { return title(t, "a") == "deck a" })
}

func TestTitleOverlay(t *testing.T) {
	fresh(t)
	assertEqual(t, failDecks(t, "title", "on"), "no deck is running")
	runDecks(t, "load", "a", video("clip1.mp4"), video("clip2.mp4"))
	assertEqual(t, overlay(t, "a"), "")
	runDecks(t, "title", "on")
	waitUntil(t, func() bool { return overlay(t, "a") == "clip1.mp4" })
	runDecks(t, "next", "a")
	waitUntil(t, func() bool { return overlay(t, "a") == "clip2.mp4" })
	runDecks(t, "load", "b", video("clip3.mp4"))
	time.Sleep(300 * time.Millisecond)
	assertEqual(t, overlay(t, "b"), "") // each deck has its own setting
	runDecks(t, "title", "off")
	waitUntil(t, func() bool { return overlay(t, "a")+overlay(t, "b") == "" })
	runDecks(t, "title", "toggle")
	waitUntil(t, func() bool { return overlay(t, "a")+overlay(t, "b") == "clip2.mp4clip3.mp4" })
	runDecks(t, "title", "toggle")
	waitUntil(t, func() bool { return overlay(t, "a")+overlay(t, "b") == "" })
	runDecks(t, "title", "b", "on")
	waitUntil(t, func() bool { return overlay(t, "b") == "clip3.mp4" })
	assertEqual(t, overlay(t, "a"), "")
	runDecks(t, "title", "toggle") // either showing, it hides both
	waitUntil(t, func() bool { return overlay(t, "a")+overlay(t, "b") == "" })
	send(t, "a", "keypress", "t")
	waitUntil(t, func() bool { return overlay(t, "a") == "clip2.mp4" })
	time.Sleep(300 * time.Millisecond)
	assertEqual(t, overlay(t, "b"), "")
}

func TestOverlayWaitsForVideo(t *testing.T) {
	fresh(t)
	runDecks(t, "load", "a", video("clip1.mp4"))
	runDecks(t, "title", "on")
	waitUntil(t, func() bool { return overlay(t, "a") == "clip1.mp4" })
	send(t, "a", "loadfile", "https://example.invalid/slow")
	waitUntil(t, func() bool { return prop[string](t, "a", "media-title") == "slow" })
	assertEqual(t, overlay(t, "a"), "")
}

func TestOverlayHidesUnderControls(t *testing.T) {
	fresh(t)
	runDecks(t, "load", "a", video("clip1.mp4"))
	runDecks(t, "title", "on")
	waitUntil(t, func() bool { return overlay(t, "a") == "clip1.mp4" })
	send(t, "a", "script-message", "osc-show")
	waitUntil(t, func() bool { return overlay(t, "a") == "" })
	waitUntil(t, func() bool { return overlay(t, "a") == "clip1.mp4" }) // back once they fade
}

func TestChapterOverlay(t *testing.T) {
	fresh(t)
	runDecks(t, "load", "a", video("chapters.mkv"), video("chapters.mp4"))
	runDecks(t, "title", "on")
	for entry, name := range []string{"chapters.mkv", "chapters.mp4"} { // they report unnamed chapters differently
		send(t, "a", "set_property", "playlist-pos", entry)
		waitUntil(t, func() bool { return overlay(t, "a") == name+" · Intro" })
		send(t, "a", "set_property", "chapter", 1)
		waitUntil(t, func() bool { return overlay(t, "a") == name })
	}
}

func TestFilmOverlay(t *testing.T) {
	fresh(t)
	runDecks(t, "load", "a", filmOf(t, "chapters.mkv"), video("chapters.mkv"))
	runDecks(t, "title", "on")
	waitUntil(t, func() bool { return overlay(t, "a") != "" })
	assertEqual(t, prop[string](t, "a", "chapter-metadata/title"), "Intro")
	assertEqual(t, overlay(t, "a"), "Film (1999)") // no chapter
	runDecks(t, "next", "a")
	waitUntil(t, func() bool { return overlay(t, "a") == "chapters.mkv · Intro" })
}

func TestQueuedTitles(t *testing.T) {
	fresh(t)
	film := filmOf(t, "clip2.mp4")
	const broken, link = "https://example.invalid/broken", "https://example.invalid/watch?v=1&t=2"
	runDecks(t, "load", "a", video("clip1.mp4"), film, broken, link)
	waitUntil(t, func() bool { return strings.Contains(runDecks(t), "4. Title of "+link+" · "+link+"\n") })
	status := runDecks(t)
	assert(t, strings.Contains(status, "2. Film (1999) · "+film+"\n"), status)
	assert(t, strings.Contains(status, "3. "+broken+"\n"), status)

	send(t, "a", "loadfile", "https://example.invalid/direct", "append") // queued without decks
	waitUntil(t, func() bool { return strings.Contains(runDecks(t), "5. Title of https://example.invalid/direct") })
}

// The mpv config's prefetch script has yt-dlp look a link up once it's next, and mpv gets that answer.
func TestNextLinkPrefetched(t *testing.T) {
	fresh(t)
	lookups := filepath.Join(t.TempDir(), "yt-dlp.log")
	t.Setenv("YT_DLP_LOG", lookups)
	log := func() string { text, _ := os.ReadFile(lookups); return string(text) }
	settled := func() string { time.Sleep(500 * time.Millisecond); return log() }
	// mpv tries most other sites' links itself before asking yt-dlp.
	const first, second = "https://youtube.com/watch?v=first", "https://youtube.com/watch?v=second"
	runDecks(t, "load", "a", video("minutes.mp4"), first)
	assertEqual(t, settled(), "") // a paused deck may sit there until the answer's stale
	runDecks(t, "live", "a")
	waitUntil(t, func() bool { return log() == first+"\n" })
	runDecks(t, "queue", "a", second)
	assertEqual(t, settled(), first+"\n") // only what's next
	runDecks(t, "move", "a", "3", "2")
	waitUntil(t, func() bool { return log() == first+"\n"+second+"\n" })
	send(t, "a", "seek", 70, "absolute") // into the last minute, where a recent answer is kept
	assertEqual(t, settled(), first+"\n"+second+"\n")
	runDecks(t, "next", "a")
	waitUntil(t, func() bool { return prop[int](t, "a", "playlist-pos") > 0 })
	time.Sleep(time.Second) // for mpv to ask, and give up on the fake's answer
	assertEqual(t, strings.Count(log(), second+"\n"), 1)
}

// Opening a link waits for yt-dlp, and mpv alone calls it by the end of its URL until then.
func TestQueuedTitleWhileOpening(t *testing.T) {
	fresh(t)
	const link = "https://example.invalid/slow"
	runDecks(t, "load", "a", video("clip1.mp4"), link)
	waitUntil(t, func() bool { return strings.Contains(runDecks(t), "2. Title of "+link) })
	runDecks(t, "next", "a")
	waitUntil(t, func() bool { return prop[string](t, "a", "path") == link })
	time.Sleep(300 * time.Millisecond) // well within yt-dlp's 2 s
	assertEqual(t, prop[string](t, "a", "media-title"), "Title of "+link)
}

func TestWindowAndStatus(t *testing.T) {
	fresh(t)
	assert(t, strings.Contains(failDecks(t, "window", "b"), "has no window"), "no deck, no window")
	runDecks(t, "load", "a", video("clip1.mp4"))
	assertEqual(t, strings.TrimSpace(runDecks(t, "window", "a")), "1")
	assert(t, strings.Contains(niriCalls(t), "fullscreen-window --id 1"), "launched decks go fullscreen")
	t.Setenv("NIRI_BROKEN", "1")
	assert(t, strings.Contains(failDecks(t, "window", "a"), "niri msg"), "niri failing isn't reported as no window")
	t.Setenv("NIRI_BROKEN", "")
	runDecks(t, "live", "a")
	status := lines(runDecks(t))
	assert(t, strings.HasPrefix(status[0], "a LIVE"), status[0])
	assertEqual(t, status[len(status)-1], "b      not running")
}

func TestSecondDeckJoinsFirstsWorkspace(t *testing.T) {
	fresh(t)
	runDecks(t, "load", "a", video("clip1.mp4"))
	assert(t, !strings.Contains(niriCalls(t), "move-window-to-workspace"), "a lone deck stays put")
	runDecks(t, "load", "b", video("clip1.mp4"))
	assert(t, strings.Contains(niriCalls(t), "move-window-to-workspace 3 --window-id 2 --focus false"),
		"deck b moves to deck a's workspace")
}

func TestKillMidSwap(t *testing.T) {
	fresh(t)
	runDecks(t, "load", "a", video("long.mp4"))
	runDecks(t, "load", "b", video("long.mp4"))
	send(t, "b", "set_property", "volume", 60)
	runDecks(t, "live", "a")
	swap, _ := startDecks(t, "swap")
	time.Sleep(200 * time.Millisecond)
	swap.Process.Signal(syscall.SIGTERM)
	waitExit(t, swap)
	for deck, volume := range map[string]float64{"a": 100, "b": 60} {
		assert(t, prop[float64](t, deck, "brightness") == 0 && math.Round(prop[float64](t, deck, "volume")) == volume,
			"deck "+deck+" restored")
	}
}

func TestHelp(t *testing.T) {
	fresh(t)
	for _, flag := range []string{"--help", "-h"} {
		assert(t, strings.HasPrefix(runDecks(t, flag), "Two mpv decks"), "help goes to stdout without failing")
	}
	assert(t, strings.HasPrefix(failDecks(t, "bogus"), "Two mpv decks"), "unknown command shows usage")
}

func TestListenOneDeck(t *testing.T) {
	fresh(t)
	runDecks(t, "load", "a", video("long.mp4"))
	runDecks(t, "live", "a")
	answerPicks(t, "0")
	plumbVideo(t, video("clip1.mp4"))
	waitUntil(t, func() bool { return len(names(t, "a")) == 2 })
	assertNames(t, "a", "long.mp4", "clip1.mp4")
	assertEqual(t, rofiLabels(t), "a · live · 1 in playlist|b · not open|mpv window")
	assert(t, !isRunning("b"), "one deck in use: no second deck launched")
	quitDecks()
	waitUntil(t, func() bool { return !listening() })
}

func TestListenOpensFirstDeck(t *testing.T) {
	fresh(t)
	listener := startListening(t, nil, "0")
	// Past a poll with no deck running: the listener has to still be there to take the video.
	time.Sleep(deckPollInterval + 500*time.Millisecond)
	plumbVideo(t, video("clip1.mp4"))
	waitUntil(t, func() bool { return isRunning("a") && len(names(t, "a")) == 1 })
	assertNames(t, "a", "clip1.mp4")
	assertEqual(t, rofiLabels(t), "a · not open|b · not open|mpv window")
	time.Sleep(deckPollInterval) // decks are noticed by polling, so a deck quit sooner may never be seen
	quitDecks()
	assertEqual(t, waitExit(t, listener), 0)
}

func TestListenWhile(t *testing.T) {
	fresh(t)
	obs := exec.Command("sleep", "60")
	if err := obs.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { obs.Process.Kill(); obs.Wait() })
	runDecks(t, "load", "a", video("long.mp4"))
	_, err := os.Stat(viewerPIDs())
	assert(t, os.IsNotExist(err), "the deck's own listener runs no MediaMTX")
	listener := startListening(t, []string{"--while", fmt.Sprint(obs.Process.Pid)}, "0", "0")
	plumbVideo(t, video("clip1.mp4")) // queued once: the listener opening deck a started has the port
	waitUntil(t, func() bool { return len(names(t, "a")) == 2 })
	quitDecks()
	time.Sleep(deckPollInterval + 500*time.Millisecond)
	// The deck's listener has stopped and this one taken over, so it can open a deck again.
	plumbVideo(t, video("clip2.mp4"))
	waitUntil(t, func() bool { return isRunning("a") && len(names(t, "a")) == 1 })
	started, err := os.ReadFile(viewerPIDs())
	if err != nil {
		t.Fatal(err)
	}
	viewer, err := strconv.Atoi(strings.TrimSpace(string(started))) // fails on two lines, had it restarted
	if err != nil {
		t.Fatal(err)
	}
	assert(t, syscall.Kill(viewer, 0) == nil, "MediaMTX runs through the takeover")
	obs.Process.Kill()
	obs.Wait()
	assertEqual(t, waitExit(t, listener), 0)
	waitUntil(t, func() bool { return syscall.Kill(viewer, 0) != nil }) // it goes with OBS
	quitDecks()
}

func TestListenWhileGivesUpWaiting(t *testing.T) {
	fresh(t)
	obs := exec.Command("sleep", "60")
	if err := obs.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { obs.Process.Kill(); obs.Wait() })
	runDecks(t, "load", "a", video("long.mp4"))
	waitUntil(t, listening)
	listener := startListening(t, []string{"--while", fmt.Sprint(obs.Process.Pid)})
	time.Sleep(2 * lockPollInterval)
	obs.Process.Kill()
	obs.Wait()
	assertEqual(t, waitExit(t, listener), 0)
	assert(t, listening(), "the deck's listener outlives it")
}

func TestListenTwoDecks(t *testing.T) {
	fresh(t)
	runDecks(t, "load", "a", video("long.mp4"))
	runDecks(t, "live", "a")
	runDecks(t, "queue", "b", video("clip2.mp4"))
	answerPicks(t, "0")
	plumbVideo(t, video("clip1.mp4"))
	waitUntil(t, func() bool { return len(names(t, "b")) == 2 })
	assertNames(t, "b", "clip2.mp4", "clip1.mp4")
	assertNames(t, "a", "long.mp4")
	assertEqual(t, rofiLabels(t), "b · off air · 1 in playlist|a · live · 1 in playlist|mpv window")
}

func TestListenPicksOtherDeckAndCancels(t *testing.T) {
	fresh(t)
	runDecks(t, "load", "a", video("long.mp4"))
	runDecks(t, "live", "a")
	runDecks(t, "queue", "b", video("clip2.mp4"))
	answerPicks(t, "", "1") // Escape, then the second choice
	plumbVideo(t, video("clip1.mp4"))
	plumbVideo(t, video("clip3.mp4"))
	// Messages are handled in order, so once clip3 lands, clip1 was already dropped.
	waitUntil(t, func() bool { return len(names(t, "a")) == 2 })
	assertNames(t, "a", "long.mp4", "clip3.mp4")
	assertNames(t, "b", "clip2.mp4")
}

func TestPageControls(t *testing.T) {
	fresh(t)
	runDecks(t, "load", "a", video("long.mp4"))
	page := openPage(t)

	assertEqual(t, page.state().Live, "")
	code, _ := page.run("live a")
	assertEqual(t, code, http.StatusOK)
	now := page.state()
	assertEqual(t, now.Live, "a")
	assertEqual(t, now.Stream, "live")
	assertEqual(t, now.Waiting, "")
	assertEqual(t, len(now.Decks), 1)
	assertEqual(t, now.Decks["a"].Title, "long.mp4")
	assertEqual(t, now.Decks["a"].Duration, 30)

	code, _ = page.run("clear a")
	assertEqual(t, code, http.StatusBadRequest) // only the page's own commands
	code, _ = page.post("/run", "http://elsewhere.example", "swap")
	assertEqual(t, code, http.StatusForbidden)
	code, message := page.run("swap")
	assert(t, code == http.StatusConflict && strings.Contains(message, "deck-b"), "a failure's reason reaches the page: "+message)

	runDecks(t, "load", "b", video("clip1.mp4"), video("long.mp4"))
	code, _ = page.run("next b")
	assertEqual(t, code, http.StatusOK)
	waitUntil(t, func() bool { return page.state().Decks["b"].Playlist[1].Current })
	assert(t, !page.state().Decks["b"].Looping, "and the page knows there's nothing after it")
	code, _ = page.run("prev b")
	assertEqual(t, code, http.StatusOK)
	waitUntil(t, func() bool { return page.state().Decks["b"].Playlist[0].Current })
	code, _ = page.run("next b")
	assertEqual(t, code, http.StatusOK)
	waitUntil(t, func() bool { return page.state().Decks["b"].Playlist[1].Current })

	code, _ = page.run("loop b on")
	assertEqual(t, code, http.StatusOK)
	code, _ = page.run("title b on")
	assertEqual(t, code, http.StatusOK)
	now = page.state()
	assert(t, now.Decks["b"].Looping && now.Decks["b"].ShowsTitle, "deck b loops and shows its title")
	assert(t, !now.Decks["a"].Looping && !now.Decks["a"].ShowsTitle, "deck a doesn't")

	code, _ = page.run("swap")
	assertEqual(t, code, http.StatusOK)
	assertEqual(t, page.state().Live, "b")

	code, _ = page.run("end-after --hibernate")
	assertEqual(t, code, http.StatusOK)
	assertEqual(t, page.state().Waiting, "end-after --hibernate")
	page.obs.Process.Kill()
	page.obs.Wait()
	waitExit(t, page.listener)
	assertEqual(t, waitingAfter(), "end-after --hibernate") // or a killed OBS would stop it hibernating
	runDecks(t, "end-after", "--cancel")
	waitUntil(t, func() bool { return waitingAfter() == "" })
}

func TestPageLinks(t *testing.T) {
	fresh(t)
	runDecks(t, "load", "b", video("long.mp4"))
	page := openPage(t)

	code, _ := page.send("/queue", "deck", "b", "link", "https://example.com/watch?v=1&t=2")
	assertEqual(t, code, http.StatusOK)
	for _, refused := range []string{video("clip1.mp4"), "file://" + video("clip1.mp4"), "--title=x", "https:", ""} {
		code, _ := page.send("/queue", "deck", "b", "link", refused)
		assertEqual(t, code, http.StatusBadRequest)
	}
	waitUntil(t, func() bool {
		playlist := page.state().Decks["b"].Playlist
		return len(playlist) == 2 && playlist[0].Current && playlist[1].Title == "Title of https://example.com/watch?v=1&t=2"
	})
}

func TestPageLibrary(t *testing.T) {
	fresh(t)
	runDecks(t, "load", "b", video("long.mp4"))

	// A folder with one video to list, and everything that mustn't be reachable through it.
	shelf := filepath.Join(t.TempDir(), "shelf")
	for _, path := range []string{"shelf/show/one.MKV", "shelf/notes.txt", "outside.mp4", "shelf-other/x.mp4"} {
		path = filepath.Join(filepath.Dir(shelf), path)
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, nil, 0o644)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(filepath.Dir(shelf), "outside.mp4"), filepath.Join(shelf, "escape.mp4")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DECKS_VIDEOS", shelf+":/no/such/folder")
	page := openPage(t)

	var listed library
	page.get("/library", &listed)
	assert(t, len(listed.Folders) == 1 && listed.Folders[0].Path == shelf &&
		slices.Equal(listed.Folders[0].Videos, []string{"show/one.MKV"}), fmt.Sprint(listed.Folders))
	assert(t, slices.Equal(listed.Unreadable, []string{"/no/such/folder"}), fmt.Sprint(listed.Unreadable))

	for _, refused := range []string{
		video("clip1.mp4"), shelf + "/../outside.mp4", shelf + "/escape.mp4", shelf + "/notes.txt", shelf + "-other/x.mp4", "show/one.MKV",
	} {
		code, _ := page.send("/queue", "deck", "b", "file", refused)
		assertEqual(t, code, http.StatusBadRequest)
	}
	code, _ := page.send("/queue", "deck", "b", "file", filepath.Join(shelf, "show/one.MKV"))
	assertEqual(t, code, http.StatusOK)
	assertNames(t, "b", "long.mp4", "one.MKV")
}

func TestPageScrub(t *testing.T) {
	fresh(t)
	runDecks(t, "load", "a", video("long.mp4"))
	runDecks(t, "load", "b", video("long.mp4"))
	runDecks(t, "live", "a")
	page := openPage(t)

	code, still := page.send("/scrub", "deck", "b", "at", "12.5", "exact", "1")
	assertEqual(t, code, http.StatusOK)
	assertEqual(t, http.DetectContentType([]byte(still)), "image/jpeg")
	assertEqual(t, math.Round(prop[float64](t, "b", "time-pos")*10), 125)
	assert(t, prop[bool](t, "b", "pause"), "scrubbing doesn't play the deck")

	code, message := page.send("/scrub", "deck", "a", "at", "12.5", "exact", "1")
	assert(t, code == http.StatusConflict && strings.Contains(message, "on air"), "the deck on air can't be scrubbed: "+message)
	assert(t, prop[float64](t, "a", "time-pos") < 10, "nor does it move")
}

func TestPageReorderAndRemove(t *testing.T) {
	fresh(t)
	runDecks(t, "load", "a", video("long.mp4"))
	runDecks(t, "load", "b", video("long.mp4"), video("clip1.mp4"))
	runDecks(t, "live", "a")
	page := openPage(t)

	// Each names the entry it means, in case the playlist has changed since the page last looked.
	code, _ := page.send("/move", "deck", "b", "from", "2", "to", "1", "filename", video("long.mp4"))
	assertEqual(t, code, http.StatusConflict)
	assertNames(t, "b", "long.mp4", "clip1.mp4")
	code, _ = page.send("/move", "deck", "b", "from", "2", "to", "1", "filename", video("clip1.mp4"))
	assertEqual(t, code, http.StatusOK)
	assertNames(t, "b", "clip1.mp4", "long.mp4")
	assert(t, page.state().Decks["b"].Playlist[1].Current, "moving entries doesn't change what's loaded")

	code, _ = page.send("/remove", "deck", "b", "entry", "1", "filename", video("long.mp4"))
	assertEqual(t, code, http.StatusConflict)
	assertNames(t, "b", "clip1.mp4", "long.mp4")
	code, _ = page.send("/remove", "deck", "b", "entry", "1", "filename", video("clip1.mp4"))
	assertEqual(t, code, http.StatusOK)
	assertNames(t, "b", "long.mp4")
	code, _ = page.send("/remove", "deck", "a", "entry", "1", "filename", video("long.mp4"))
	assertEqual(t, code, http.StatusConflict) // it's on air
	assertNames(t, "a", "long.mp4")
}

func TestPick(t *testing.T) {
	fresh(t)
	runDecks(t, "load", "a", video("long.mp4"))
	runDecks(t, "live", "a")
	runDecks(t, "load", "b", video("clip1.mp4"))
	if err := os.WriteFile(rofiPicks, []byte("0\n\n"), 0o644); err != nil { // the first choice, then Escape
		t.Fatal(err)
	}
	assertEqual(t, runDecks(t, "pick", "2 videos"), "b\n")
	assertEqual(t, rofiLabels(t), "b · off air · 1 in playlist|a · live · 1 in playlist")
	failDecks(t, "pick", "2 videos")
}

func TestListenOnlyOnce(t *testing.T) {
	fresh(t)
	runDecks(t, "load", "a", video("long.mp4"))
	waitUntil(t, listening)
	assert(t, strings.Contains(failDecks(t, "listen"), "already running"), "a second listener would queue everything twice")
}

// --- harness ---

func setup(scratch string) error {
	realMPV, err := exec.LookPath("mpv")
	if err != nil {
		return err
	}
	fakes := filepath.Join(scratch, "bin")
	videos = filepath.Join(scratch, "videos")
	niriLog = filepath.Join(scratch, "niri.log")
	niriCast = filepath.Join(scratch, "niri.cast") // the fake's dynamic cast target
	rofiLog = filepath.Join(scratch, "rofi.log")
	rofiPicks = filepath.Join(scratch, "rofi.picks")
	callLog = filepath.Join(scratch, "calls.log")
	// socketPath reads runtimeDir, which was set from the real environment; the tests' own IPC
	// must reach the test decks, not the live ones.
	runtimeDir = filepath.Join(scratch, "run")
	for _, dir := range []string{fakes, videos, runtimeDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	for name, body := range map[string]string{
		"niri": fakeNiri, "wl-paste": fakeWlPaste, "notify-send": "#!/bin/sh\n", "mpv": fmt.Sprintf(fakeMPV, realMPV), "rofi": fakeRofi,
		"yt-dlp": fakeYtDlp, "loginctl": logCall, "pkill": logCall, "dbus-send": fakeDBusSend,
		"mediamtx": fakeMediaMTX,
	} {
		if err := os.WriteFile(filepath.Join(fakes, name), []byte(body), 0o755); err != nil {
			return err
		}
	}
	for name, value := range map[string]string{
		"PATH": fakes + ":" + scratch + ":" + os.Getenv("PATH"), "NIRI_LOG": niriLog, "NIRI_CAST": niriCast,
		"XDG_RUNTIME_DIR": runtimeDir, "CLIPBOARD": "", "ROFI_LOG": rofiLog, "ROFI_PICKS": rofiPicks,
		"CALL_LOG": callLog, "YT_DLP_LOG": os.DevNull, "CAN_HIBERNATE": "yes",
	} {
		os.Setenv(name, value)
	}
	for _, name := range []string{"niri", "loginctl", "pkill", "mediamtx"} {
		if path, _ := exec.LookPath(name); path != filepath.Join(fakes, name) {
			return fmt.Errorf("fake %s is not first on PATH; refusing to run against the real one", name)
		}
	}

	// A free port, as the real page may be up.
	free, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	os.Setenv("DECKS_PAGE", free.Addr().String())
	free.Close()

	decksPath = filepath.Join(scratch, "decks")
	build := exec.Command("go", "build", "-o", decksPath, ".")
	build.Stdout, build.Stderr = os.Stderr, os.Stderr
	if err := build.Run(); err != nil {
		return fmt.Errorf("building decks: %w", err)
	}

	// Sparse keyframes (every 5 s) so a sloppy keyframe seek would show up in the rewind check.
	for name, source := range map[string]string{"long.mp4": "testsrc=d=30:r=30", "clip1.mp4": "testsrc=d=1:r=30", "minutes.mp4": "testsrc=d=120:r=1"} {
		encode := exec.Command("ffmpeg", "-loglevel", "error", "-f", "lavfi", "-i", source,
			"-c:v", "libx264", "-g", "150", "-pix_fmt", "yuv420p", video(name))
		encode.Stderr = os.Stderr
		if err := encode.Run(); err != nil {
			return fmt.Errorf("encoding %s: %w", name, err)
		}
	}
	// Two chapters, the second unnamed.
	chapters := filepath.Join(scratch, "chapters.txt")
	if err := os.WriteFile(chapters, []byte(";FFMETADATA1\n[CHAPTER]\nTIMEBASE=1/1\nSTART=0\nEND=10\ntitle=Intro\n"+
		"[CHAPTER]\nTIMEBASE=1/1\nSTART=10\nEND=30\n"), 0o644); err != nil {
		return err
	}
	for _, name := range []string{"chapters.mkv", "chapters.mp4"} {
		mux := exec.Command("ffmpeg", "-loglevel", "error", "-i", video("long.mp4"), "-f", "ffmetadata", "-i", chapters,
			"-map_chapters", "1", "-c", "copy", video(name))
		mux.Stderr = os.Stderr
		if err := mux.Run(); err != nil {
			return fmt.Errorf("muxing %s: %w", name, err)
		}
	}
	clip, err := os.ReadFile(video("clip1.mp4"))
	if err != nil {
		return err
	}
	for _, name := range []string{"clip2.mp4", "clip3.mp4", "clip4.mp4"} {
		if err := os.WriteFile(video(name), clip, 0o644); err != nil {
			return err
		}
	}
	return nil
}

func fresh(t *testing.T) {
	t.Helper()
	quitDecks()
	stopListener()
	os.Remove(viewerPIDs())
	os.Remove(niriCast)
	os.Remove(callLog)
	if err := os.WriteFile(niriLog, nil, 0o644); err != nil {
		t.Fatal(err)
	}
}

func quitDecks() {
	for _, deck := range decks {
		if !isRunning(deck) {
			continue
		}
		ipc(deck, "quit")
		for deadline := time.Now().Add(5 * time.Second); isRunning(deck) && time.Now().Before(deadline); {
			time.Sleep(50 * time.Millisecond)
		}
	}
}

// listening reports whether a listener holds the video port.
func listening() bool { return instance.Signal("plumb-video", 0) == nil }

// stopListener stops the listener opening a deck started, rather than waiting for it to see them quit.
func stopListener() {
	instance.Signal("plumb-video", syscall.SIGTERM)
	for deadline := time.Now().Add(5 * time.Second); listening() && time.Now().Before(deadline); {
		time.Sleep(20 * time.Millisecond)
	}
}

// startPlumber runs a plumber for the tests alone, in its own namespace, with one rule that sends
// everything to the video port.
func startPlumber(scratch string) (stop func(), err error) {
	namespace := filepath.Join(scratch, "ns")
	rules := filepath.Join(scratch, "plumbing")
	if err := os.MkdirAll(namespace, 0o700); err != nil {
		return nil, err
	}
	if err := os.WriteFile(rules, []byte("type is text\ndata matches '.*'\nplumb to video\n"), 0o644); err != nil {
		return nil, err
	}
	os.Setenv("NAMESPACE", namespace)
	plumber := exec.Command(plan9+"plumber", "-f", "-p", rules)
	plumber.Stderr = os.Stderr
	// Its own group, so stopping it also stops the 9pserve it starts.
	plumber.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := plumber.Start(); err != nil {
		return nil, err
	}
	stop = func() { syscall.Kill(-plumber.Process.Pid, syscall.SIGKILL); plumber.Wait() }
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(namespace, "plumb")); err == nil {
			return stop, nil
		}
		if time.Now().After(deadline) {
			stop()
			return nil, errors.New("test plumber didn't start")
		}
	}
}

// bedPage is the page as served by a listener running for obs, a stand-in process.
type bedPage struct {
	t             *testing.T
	url           string
	obs, listener *exec.Cmd
}

func openPage(t *testing.T) bedPage {
	t.Helper()
	startOBS(t, true)
	obs := exec.Command("sleep", "60")
	if err := obs.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { obs.Process.Kill(); obs.Wait() })
	page := bedPage{t, "http://" + os.Getenv("DECKS_PAGE"), obs, startListening(t, []string{"--while", fmt.Sprint(obs.Process.Pid)})}
	waitUntil(t, func() bool {
		response, err := http.Get(page.url)
		if err == nil {
			response.Body.Close()
		}
		return err == nil
	})
	return page
}

func (p bedPage) get(path string, into any) {
	p.t.Helper()
	response, err := http.Get(p.url + path)
	if err != nil {
		p.t.Fatal(err)
	}
	defer response.Body.Close()
	if err := json.NewDecoder(response.Body).Decode(into); err != nil {
		p.t.Fatal(err)
	}
}

func (p bedPage) state() pageState {
	p.t.Helper()
	var state pageState
	p.get("/state", &state)
	return state
}

func (p bedPage) run(command string) (int, string) {
	p.t.Helper()
	return p.post("/run", p.url, command)
}

// send posts a form, given as names each followed by its value.
func (p bedPage) send(path string, fields ...string) (int, string) {
	p.t.Helper()
	form := neturl.Values{}
	for i := 0; i < len(fields); i += 2 {
		form.Set(fields[i], fields[i+1])
	}
	return p.post(path, p.url, form.Encode())
}

func (p bedPage) post(path, origin, body string) (int, string) {
	p.t.Helper()
	request, err := http.NewRequest("POST", p.url+path, strings.NewReader(body))
	if err != nil {
		p.t.Fatal(err)
	}
	request.Header.Set("Origin", origin)
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		p.t.Fatal(err)
	}
	defer response.Body.Close()
	answer, err := io.ReadAll(response.Body)
	if err != nil {
		p.t.Fatal(err)
	}
	return response.StatusCode, string(answer)
}

// fakeOBS answers as the obs-control plugin does.
type fakeOBS struct{ live atomic.Bool }

// startOBS has OBS streaming; unless stops, it ignores being told to stop.
func startOBS(t *testing.T, stops bool) *fakeOBS {
	t.Helper()
	listener, err := net.Listen("unix", filepath.Join(runtimeDir, "obs-control.sock"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	obs := &fakeOBS{}
	obs.live.Store(true)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			command, _ := bufio.NewReader(conn).ReadString('\n')
			switch {
			case command == "stop\n":
				if stops {
					obs.live.Store(false)
				}
				fmt.Fprintln(conn, "stopping")
			case obs.live.Load():
				fmt.Fprintln(conn, "live")
			default:
				fmt.Fprintln(conn, "off")
			}
			conn.Close()
		}
	}()
	return obs
}

func looping(t *testing.T, deck string) bool {
	t.Helper()
	return raw(t, deck, "loop-playlist") == `"inf"`
}

// calls is every loginctl and pkill decks ran, in order.
func calls() string {
	log, _ := os.ReadFile(callLog)
	return string(log)
}

// viewerPIDs is where the mediamtx fake leaves the PID of each time it was started.
func viewerPIDs() string { return filepath.Join(runtimeDir, "mediamtx.pids") }

// answerPicks has rofi answer picks in turn.
func answerPicks(t *testing.T, picks ...string) {
	t.Helper()
	if err := os.WriteFile(rofiPicks, []byte(strings.Join(picks, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// startListening runs decks listen with flags, and rofi answering picks in turn.
func startListening(t *testing.T, flags []string, picks ...string) *exec.Cmd {
	t.Helper()
	answerPicks(t, picks...)
	listener, _ := startDecks(t, append([]string{"listen"}, flags...)...)
	t.Cleanup(func() {
		if listener.ProcessState == nil {
			listener.Process.Kill()
			listener.Wait()
		}
	})
	return listener
}

// plumbVideo sends a video to the video port, retrying until the listener has the port open: until
// then the plumber refuses the message, as the test rule has no fallback.
func plumbVideo(t *testing.T, video string) {
	t.Helper()
	waitUntil(t, func() bool { return exec.Command(plan9+"plumb", "-d", "video", video).Run() == nil })
}

func rofiLabels(t *testing.T) string {
	t.Helper()
	log, err := os.ReadFile(rofiLog)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(lines(string(log)), "|")
}

func video(name string) string { return filepath.Join(videos, name) }

// runDecks runs decks, which must succeed, and returns its stdout.
func runDecks(t *testing.T, args ...string) string {
	t.Helper()
	var stdout, stderr bytes.Buffer
	cmd := exec.Command(decksPath, args...)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("decks %s failed: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String()
}

// failDecks runs decks, which must fail, and returns its error message.
func failDecks(t *testing.T, args ...string) string {
	t.Helper()
	var stderr bytes.Buffer
	cmd := exec.Command(decksPath, args...)
	cmd.Stderr = &stderr
	if cmd.Run() == nil {
		t.Fatalf("decks %s should have failed", strings.Join(args, " "))
	}
	return strings.TrimSpace(stderr.String())
}

// startDecks runs decks in the background, for commands that block or that a test kills.
func startDecks(t *testing.T, args ...string) (*exec.Cmd, *bytes.Buffer) {
	t.Helper()
	var stderr bytes.Buffer
	cmd := exec.Command(decksPath, args...)
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	return cmd, &stderr
}

func waitExit(t *testing.T, cmd *exec.Cmd) int {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-done:
		return cmd.ProcessState.ExitCode()
	case <-time.After(5 * time.Second):
		cmd.Process.Kill()
		t.Fatalf("decks %s still running", strings.Join(cmd.Args[1:], " "))
		return 0
	}
}

// onAir is the deck decks reports as live, or "".
func onAir(t *testing.T) string {
	t.Helper()
	for _, line := range lines(runDecks(t, "status")) {
		if len(line) >= 6 && line[2:6] == "LIVE" {
			return line[:1]
		}
	}
	return ""
}

// recordEvents collects the deck's mpv events until the returned stop is called. mpv broadcasts
// events to every IPC client, so a second connection sees what decks makes a deck do.
func recordEvents(t *testing.T, deck string) (stop func() []string) {
	t.Helper()
	conn, err := net.Dial("unix", socketPath(deck))
	if err != nil {
		t.Fatal(err)
	}
	var events []string
	done := make(chan struct{})
	go func() {
		defer close(done)
		messages := json.NewDecoder(conn)
		for {
			var message struct {
				Event string `json:"event"`
			}
			if messages.Decode(&message) != nil {
				return
			}
			events = append(events, message.Event)
		}
	}()
	return func() []string {
		conn.Close()
		<-done
		return events
	}
}

func sampleBrightness(t *testing.T, deck string, action func()) []float64 {
	t.Helper()
	var levels []float64
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
			}
			if level, err := get[float64](deck, "brightness"); err == nil {
				levels = append(levels, level)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
	action()
	close(stop)
	<-done
	return append(levels, prop[float64](t, deck, "brightness"))
}

type entry struct {
	Filename string `json:"filename"`
	Current  bool   `json:"current"`
}

func prop[T any](t *testing.T, deck, name string) T {
	t.Helper()
	value, err := get[T](deck, name)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

// raw is a property's JSON, for properties mpv reports as more than one type (keep-open: true or "always").
func raw(t *testing.T, deck, name string) string {
	t.Helper()
	return string(prop[json.RawMessage](t, deck, name))
}

func send(t *testing.T, deck string, command ...any) json.RawMessage {
	t.Helper()
	data, err := ipc(deck, command...)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// filmOf links a test video into a folder with a .nfo, making it the film "Film (1999)".
func filmOf(t *testing.T, name string) string {
	t.Helper()
	film := filepath.Join(t.TempDir(), "film"+filepath.Ext(name))
	if err := os.Symlink(video(name), film); err != nil {
		t.Fatal(err)
	}
	nfo := "<movie><title>Film</title><year>1999</year></movie>"
	if err := os.WriteFile(filepath.Join(filepath.Dir(film), "film.nfo"), []byte(nfo), 0o644); err != nil {
		t.Fatal(err)
	}
	return film
}

func title(t *testing.T, deck string) string { t.Helper(); return expand(t, deck, "title") }

func overlay(t *testing.T, deck string) string { t.Helper(); return expand(t, deck, "osd-msg1") }

// expand is a text option as mpv displays it, with the properties it names filled in.
func expand(t *testing.T, deck, option string) string {
	t.Helper()
	var expanded string
	if err := json.Unmarshal(send(t, deck, "expand-text", prop[string](t, deck, option)), &expanded); err != nil {
		t.Fatal(err)
	}
	return expanded
}

func names(t *testing.T, deck string) []string {
	t.Helper()
	var names []string
	for _, e := range prop[[]entry](t, deck, "playlist") {
		names = append(names, filepath.Base(e.Filename))
	}
	return names
}

func niriCalls(t *testing.T) string {
	t.Helper()
	calls, err := os.ReadFile(niriLog)
	if err != nil {
		t.Fatal(err)
	}
	return string(calls)
}

func lines(s string) []string { return strings.Split(strings.TrimRight(s, "\n"), "\n") }

func waitUntil(t *testing.T, condition func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !condition(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for mpv")
		}
	}
}

func assert(t *testing.T, ok bool, why string) {
	t.Helper()
	if !ok {
		t.Fatal(why)
	}
}

func assertEqual[T comparable](t *testing.T, got, want T) {
	t.Helper()
	if got != want {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func assertNames(t *testing.T, deck string, want ...string) {
	t.Helper()
	if got := names(t, deck); !slices.Equal(got, want) {
		t.Fatalf("deck %s playlist: got %v, want %v", deck, got, want)
	}
}
