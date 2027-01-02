// Command decks runs two mpv decks, a and b, swapped on the niri dynamic cast like DJ decks.
// See usage for the commands.
package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/ramblingenzyme/scripts/internal/niri"
)

const usage = `Two mpv decks, a and b, swapped on the niri dynamic cast like DJ decks.

Loading (a video is a URL or a file path; with none given, each clipboard line is one):
  decks load <deck> [video...]    replace the deck's playlist, paused
  decks queue <deck> [video...]   append to the deck's playlist
  decks listen [--while <pid>]    ask in rofi which deck gets each video plumbed to the video port,
                                  until both decks quit (started before them, it waits for one), or
                                  with --while, until process pid exits instead, taking over from a
                                  listener already running once that one stops. Meanwhile it serves a
                                  page at :8890 to watch and run the stream from another machine, with
                                  OBS's recording output, which MediaMTX plays at :8889/live/. The page
                                  offers the videos in $DECKS_VIDEOS, folders separated by colons, which
                                  start_studio sets. Opening a deck starts a plain one if none is running

Playlist (entries are numbered as in ` + "`decks status`" + `):
  decks next <deck>               skip to the deck's next entry
  decks prev <deck>               step back to the deck's previous entry
  decks jump <deck> <n>           go to entry n
  decks move <deck> <n> <m>       put entry n at position m
  decks remove <deck> <n>         drop entry n
  decks clear <deck>              drop everything queued, keep the current video
  decks loop <deck> on|off        restart the playlist when it runs out

On air:
  decks live <deck>               cast the deck and play it, pause the other
  decks swap                      put the off-air deck live
  decks swap-after                swap when the live deck's current video ends
  decks end-after [--playlist] [--hibernate]
                                  when the live deck's current video ends, or its playlist, fade to
                                  black, hold it for 15 s, stop the stream, and hibernate. Follows a swap
                                  made while it waits. For the playlist, looping is off until it's done
  decks end-after --cancel        call off a waiting end-after or swap-after
  decks title on|off|toggle       show each deck's video and chapter title over its picture; off until
                                  turned on, and t on a deck toggles it

Info:
  decks [status]                  show each deck's state and playlist
  decks window <deck>             print the deck's niri window id
  decks pick <message>            ask in rofi for a deck, showing message, and print it
`

var (
	decks      = [...]string{"a", "b"}
	mpvCommand = []string{"mpv", "--profile=deck"}
	runtimeDir = cmp.Or(os.Getenv("XDG_RUNTIME_DIR"), "/tmp")
)

const (
	windowTimeout = 5 * time.Second
	fadeDuration  = 400 * time.Millisecond
	fadeTick      = 25 * time.Millisecond // finer than a 30 fps frame, so no visible stepping
)

var errUsage = errors.New("usage")

func main() {
	// Cancelled on a kill, so the cleanup in live and swapAfter still runs.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	err := run(ctx, os.Args[1:])
	switch {
	case err == nil, errors.Is(err, context.Canceled):
	case errors.Is(err, errUsage):
		fmt.Fprint(os.Stderr, usage)
		os.Exit(1)
	default:
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	switch {
	case len(args) == 0 || len(args) == 1 && args[0] == "status":
		return status()
	case len(args) == 1 && (args[0] == "-h" || args[0] == "--help"):
		fmt.Print(usage)
		return nil
	case len(args) == 1 && args[0] == "swap":
		deck, err := requireLiveDeck()
		if err != nil {
			return err
		}
		return live(ctx, otherDeck(deck), true)
	case len(args) == 1 && args[0] == "swap-after":
		return swapAfter(ctx)
	case len(args) == 2 && args[0] == "end-after" && args[1] == "--cancel":
		return cancelAfter()
	case len(args) > 0 && args[0] == "end-after":
		flags := args[1:]
		if slices.ContainsFunc(flags, func(flag string) bool { return flag != "--playlist" && flag != "--hibernate" }) {
			return errUsage
		}
		return endAfter(ctx, slices.Contains(flags, "--playlist"), slices.Contains(flags, "--hibernate"))
	case len(args) == 2 && args[0] == "title" && (args[1] == "on" || args[1] == "off"):
		return showTitles(args[1] == "on")
	case len(args) == 2 && args[0] == "title" && args[1] == "toggle":
		return toggleTitles()
	case len(args) == 2 && args[0] == "pick":
		deck, err := pick(ctx, args[1])
		if err != nil {
			return err
		}
		fmt.Println(deck)
		return nil
	case len(args) == 1 && args[0] == "listen":
		return listen(ctx, decksQuit())
	case len(args) == 3 && args[0] == "listen" && args[1] == "--while" && isNumber(args[2]):
		pid, _ := strconv.Atoi(args[2])
		return listenWhile(ctx, pid)
	case len(args) < 2 || !isDeck(args[1]):
		return errUsage
	}

	command, deck, rest := args[0], args[1], args[2:]
	switch {
	case command == "load":
		return load(ctx, deck, true, rest)
	case command == "queue":
		return load(ctx, deck, false, rest)
	case command == "clear" && len(rest) == 0:
		return do(deck, "playlist-clear")
	case command == "loop" && len(rest) == 1 && (rest[0] == "on" || rest[0] == "off"):
		return set(deck, "loop-playlist", map[string]string{"on": "inf", "off": "no"}[rest[0]])
	case command == "next" && len(rest) == 0:
		return moveOn(deck, "playlist-next")
	case command == "prev" && len(rest) == 0:
		return moveOn(deck, "playlist-prev")
	case command == "jump" && len(rest) == 1 && isNumber(rest[0]):
		index, err := entryIndex(deck, rest[0])
		if err != nil {
			return err
		}
		return moveOn(deck, "set_property", "playlist-pos", index)
	case command == "remove" && len(rest) == 1 && isNumber(rest[0]):
		return remove(deck, rest[0])
	case command == "move" && len(rest) == 2 && isNumber(rest[0]) && isNumber(rest[1]):
		return move(deck, rest[0], rest[1])
	case command == "live" && len(rest) == 0:
		return live(ctx, deck, true)
	case command == "window" && len(rest) == 0:
		window, err := requireDeckWindow(deck)
		if err != nil {
			return err
		}
		fmt.Println(window.ID)
		return nil
	}
	return errUsage
}

// --- loading ---

// load takes the videos from the clipboard if none are given.
func load(ctx context.Context, deck string, replace bool, videos []string) error {
	if replace {
		onAir, err := liveDeck()
		if err != nil {
			return err
		}
		if onAir == deck {
			return fmt.Errorf("deck %s is live; load deck %s or swap first", deck, otherDeck(deck))
		}
	}
	if len(videos) == 0 {
		var err error
		if videos, err = clipboardLines(); err != nil {
			return err
		}
	}
	targets := make([]string, len(videos))
	for i, video := range videos { // all checked before any is queued
		var err error
		if targets[i], err = toMPVTarget(video); err != nil {
			return err
		}
	}

	if !isRunning(deck) {
		if err := launch(ctx, deck); err != nil {
			return err
		}
		startListener()
	}
	mode := "append-play" // on an idle deck plain append only lists the video, it doesn't load it
	if replace {
		if err := set(deck, "pause", true); err != nil {
			return err
		}
		mode = "replace"
	}
	if err := do(deck, "loadfile", targets[0], mode); err != nil {
		return err
	}
	for _, target := range targets[1:] {
		if err := do(deck, "loadfile", target, "append"); err != nil {
			return err
		}
	}
	return nil
}

func toMPVTarget(video string) (string, error) {
	if video == "" { // filepath.Abs would make it the working directory, which mpv plays as a playlist
		return "", errors.New("empty video path")
	}
	if strings.Contains(video, "://") { // web URLs and file:// URIs; mpv decodes both
		return video, nil
	}
	if video == "~" || strings.HasPrefix(video, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		video = home + video[1:]
	}
	path, err := filepath.Abs(video)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(path); err != nil {
		return "", fmt.Errorf("no such file: %s", path)
	}
	return path, nil
}

func clipboardLines() ([]string, error) {
	text, err := exec.Command("wl-paste", "--type", "text").Output()
	// wl-paste exits 1 when the clipboard is empty or holds no text, as for a copied image.
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return nil, errNoClipboardText
	}
	if err != nil {
		return nil, fmt.Errorf("wl-paste: %w", err)
	}
	var lines []string
	for _, line := range strings.Split(string(text), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	if len(lines) == 0 {
		return nil, errNoClipboardText
	}
	return lines, nil
}

var errNoClipboardText = errors.New("no text on the clipboard")

func launch(ctx context.Context, deck string) error {
	args := append(mpvCommand[1:],
		"--input-ipc-server="+socketPath(deck),
		"--title=deck "+deck+"${?media-title: · ${media-title}}")
	if other := otherDeck(deck); isRunning(other) { // so a swap doesn't drop or bring back the title
		showing, err := showsTitle(other)
		if err != nil {
			return err
		}
		if showing {
			args = append(args, "--script-opts-append="+titleOption+"=yes")
		}
	}
	mpv := exec.Command(mpvCommand[0], args...)
	mpv.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := mpv.Start(); err != nil {
		return err
	}
	mpv.Process.Release()

	deadline := time.Now().Add(windowTimeout)
	for time.Now().Before(deadline) {
		if isRunning(deck) {
			window, found, err := deckWindow(deck)
			if err != nil {
				return err
			}
			if found {
				if err := joinOtherDeck(deck, window.ID); err != nil {
					return err
				}
				// Both decks fill the screen, so swapping never changes the cast's frame size.
				return niri.Action("fullscreen-window", "--id", strconv.FormatInt(window.ID, 10))
			}
		}
		if err := sleep(ctx, 250*time.Millisecond); err != nil {
			return err
		}
	}
	return fmt.Errorf("deck %s: no window after %v", deck, windowTimeout)
}

// --- playlist ---

// entryIndex turns a 1-based entry number, as status shows it, into mpv's 0-based index.
func entryIndex(deck, number string) (int, error) {
	n, _ := strconv.Atoi(number)
	count, err := get[int](deck, "playlist-count")
	if err != nil {
		return 0, err
	}
	if n < 1 || n > count {
		return 0, fmt.Errorf("deck %s has no entry %d (1-%d)", deck, n, count)
	}
	return n - 1, nil
}

// moveOn runs a command that changes the deck's entry. mpv pauses a deck that has run out, and it would
// stay paused on the new entry, so on air it's set playing again.
func moveOn(deck string, command ...any) error {
	ranOut, err := get[bool](deck, "eof-reached")
	if err != nil {
		return err
	}
	if err := do(deck, command...); err != nil || !ranOut {
		return err
	}
	onAir, err := liveDeck()
	if err != nil || onAir != deck {
		return err
	}
	return set(deck, "pause", false)
}

func remove(deck, number string) error {
	index, err := entryIndex(deck, number)
	if err != nil {
		return err
	}
	onAir, err := liveDeck()
	if err != nil {
		return err
	}
	if deck == onAir {
		position, err := get[int](deck, "playlist-pos")
		if err != nil {
			return err
		}
		if index == position {
			return fmt.Errorf("entry %s is on air on deck %s; swap first", number, deck)
		}
	}
	return do(deck, "playlist-remove", index)
}

func move(deck, from, to string) error {
	source, err := entryIndex(deck, from)
	if err != nil {
		return err
	}
	target, err := entryIndex(deck, to)
	if err != nil {
		return err
	}
	// playlist-move inserts before its target, so moving down has to aim one past it.
	if source < target {
		target++
	}
	return do(deck, "playlist-move", source, target)
}

// cueNext steps past the finished video so swapping back starts the next one.
func cueNext(deck string) error {
	position, err := get[int](deck, "playlist-pos")
	if err != nil {
		return err
	}
	count, err := get[int](deck, "playlist-count")
	if err != nil {
		return err
	}
	looping, err := isLooping(deck)
	if err != nil {
		return err
	}
	if position >= count-1 && !looping {
		return nil
	}
	return do(deck, "playlist-next")
}

func isLooping(deck string) (bool, error) {
	// Off is false or "no"; on is "inf", a count or "force".
	value, err := get[json.RawMessage](deck, "loop-playlist")
	return string(value) != "false" && string(value) != `"no"`, err
}

// --- on air ---

// live dips to black: fades the on-air deck out, cuts the cast on black, fades the new deck in.
// rewind steps the outgoing deck back over what went out faded, so swapping back replays it.
func live(ctx context.Context, deck string, rewind bool) (err error) {
	other := otherDeck(deck)
	onAir, err := liveDeck()
	if err != nil {
		return err
	}
	fading := onAir != deck
	out := onAir
	if !fading {
		out = ""
	}
	volumes := map[string]float64{}
	for _, d := range []string{deck, out} {
		if d == "" {
			continue
		}
		if volumes[d], err = get[float64](d, "volume"); err != nil {
			return err
		}
	}
	defer func() { // an interrupted swap must not leave a deck black or silent on air
		for d, volume := range volumes {
			if isRunning(d) {
				err = errors.Join(err, restore(d, volume))
			}
		}
	}()

	if fading {
		if err := set(deck, "brightness", -100); err != nil {
			return err
		}
		if err := set(deck, "volume", 0); err != nil {
			return err
		}
	}
	if out != "" {
		if err := fade(ctx, out, volumes[out], 1, 0); err != nil {
			return err
		}
	}
	window, err := requireDeckWindow(deck)
	if err != nil {
		return err
	}
	if err := niri.Action("set-dynamic-cast-window", "--id", strconv.FormatInt(window.ID, 10)); err != nil {
		return err
	}
	if err := set(deck, "pause", false); err != nil {
		return err
	}
	if isRunning(other) {
		if err := set(other, "pause", true); err != nil {
			return err
		}
	}
	if out != "" {
		if err := restore(out, volumes[out]); err != nil {
			return err
		}
		// A deck held on its last frame faded a still; there's nothing to replay.
		held, err := get[bool](out, "eof-reached")
		if err != nil {
			return err
		}
		if rewind && !held {
			if err := do(out, "seek", -fadeDuration.Seconds(), "relative+exact"); err != nil {
				return err
			}
		}
	}
	if fading {
		return fade(ctx, deck, volumes[deck], 0, 1)
	}
	return nil
}

func fade(ctx context.Context, deck string, volume, start, end float64) error {
	// Paced by the clock, not a step count: mpv takes about a frame to apply each brightness change,
	// so fixed steps would stretch the fade at low frame rates.
	began := time.Now()
	for {
		tick := time.Now()
		t := min(float64(tick.Sub(began))/float64(fadeDuration), 1)
		eased := t * t * (3 - 2*t) // smoothstep; mpv's volume is already cubic, so no extra audio curve
		level := start + (end-start)*eased
		if err := set(deck, "brightness", math.RoundToEven(-100*(1-level))); err != nil {
			return err
		}
		if err := set(deck, "volume", volume*level); err != nil {
			return err
		}
		if t == 1 {
			return nil
		}
		if err := sleep(ctx, fadeTick-time.Since(tick)); err != nil {
			return err
		}
	}
}

func restore(deck string, volume float64) error {
	if err := set(deck, "brightness", 0); err != nil {
		return err
	}
	return set(deck, "volume", volume)
}

// titleOption is the script-opt that has the mpv config's titles.lua show the title.
const titleOption = "titles-show"

// showTitles sets both decks, so the title stays on or off through a swap.
func showTitles(on bool) error {
	running := false
	for _, deck := range decks {
		if !isRunning(deck) {
			continue
		}
		running = true
		value := map[bool]string{true: "yes", false: "no"}[on]
		if err := do(deck, "change-list", "script-opts", "append", titleOption+"="+value); err != nil {
			return err
		}
	}
	if !running {
		return errors.New("no deck is running")
	}
	return nil
}

func toggleTitles() error {
	for _, deck := range decks {
		if !isRunning(deck) {
			continue
		}
		showing, err := showsTitle(deck)
		if err != nil {
			return err
		}
		return showTitles(!showing) // the decks always match, so the first one running decides
	}
	return errors.New("no deck is running")
}

func showsTitle(deck string) (bool, error) {
	options, err := get[map[string]string](deck, "script-opts")
	return options[titleOption] == "yes", err
}

// --- info ---

func status() error {
	onAir, err := liveDeck()
	if err != nil {
		return err
	}
	for _, deck := range decks {
		marker := "    "
		if deck == onAir {
			marker = "LIVE"
		}
		if !isRunning(deck) {
			fmt.Printf("%s %s not running\n", deck, marker)
			continue
		}
		paused, err := get[bool](deck, "pause")
		if err != nil {
			return err
		}
		position, err := get[*float64](deck, "time-pos")
		if err != nil {
			return err
		}
		duration, err := get[*float64](deck, "duration")
		if err != nil {
			return err
		}
		looping, err := isLooping(deck)
		if err != nil {
			return err
		}
		state := map[bool]string{true: "paused ", false: "playing"}[paused]
		loop := map[bool]string{true: " loop", false: ""}[looping]
		fmt.Printf("%s %s %s %s / %s%s\n", deck, marker, state, clock(position), clock(duration), loop)

		playlist, err := readPlaylist(deck)
		if err != nil {
			return err
		}
		for i, entry := range playlist {
			cursor := map[bool]string{true: ">", false: " "}[entry.Current]
			label := entry.Filename
			if entry.Title != "" {
				label = entry.Title + " · " + entry.Filename
			}
			fmt.Printf("   %s %d. %s\n", cursor, i+1, label)
		}
	}
	return nil
}

type playlistEntry struct {
	Filename string `json:"filename"`
	Title    string `json:"title"` // "" until it's known
	Current  bool   `json:"current"`
}

func readPlaylist(deck string) ([]playlistEntry, error) {
	playlist, err := get[[]playlistEntry](deck, "playlist")
	if err != nil {
		return nil, err
	}
	// The mpv config's titles.lua titles what hasn't played yet. Read from the top: mpv fails on a path
	// under user-data that nothing has set.
	userData, err := get[struct {
		Titles map[string]string `json:"titles"`
	}](deck, "user-data")
	if err != nil {
		return nil, err
	}
	for i, entry := range playlist {
		playlist[i].Title = cmp.Or(entry.Title, userData.Titles[entry.Filename])
	}
	return playlist, nil
}

func clock(seconds *float64) string {
	if seconds == nil {
		return "--:--"
	}
	s := int(*seconds)
	h, m := s/3600, s/60%60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, s%60)
	}
	return fmt.Sprintf("%d:%02d", m, s%60)
}

// --- niri ---

// liveDeck is the deck niri's dynamic cast shows, or "" for none.
func liveDeck() (string, error) {
	cast, err := niri.CastWindow()
	if err != nil || cast == 0 {
		return "", err
	}
	for _, deck := range decks {
		if !isRunning(deck) {
			continue
		}
		window, found, err := deckWindow(deck)
		if err != nil {
			return "", err
		}
		if found && window.ID == cast {
			return deck, nil
		}
	}
	return "", nil
}

func requireLiveDeck() (string, error) {
	deck, err := liveDeck()
	if err == nil && deck == "" {
		err = errors.New("no deck is live yet; run: decks live <deck>")
	}
	return deck, err
}

func deckWindow(deck string) (niri.Window, bool, error) {
	pid, err := get[int](deck, "pid")
	if err != nil {
		return niri.Window{}, false, err
	}
	windows, err := niri.Windows()
	if err != nil {
		return niri.Window{}, false, err
	}
	for _, w := range windows {
		if w.PID == pid {
			return w, true, nil
		}
	}
	return niri.Window{}, false, nil
}

func requireDeckWindow(deck string) (niri.Window, error) {
	if !isRunning(deck) {
		return niri.Window{}, fmt.Errorf("deck %s has no window; it isn't running", deck)
	}
	window, found, err := deckWindow(deck)
	if err == nil && !found {
		err = fmt.Errorf("deck %s has no window", deck)
	}
	return window, err
}

// joinOtherDeck moves a newly launched deck's window to the other deck's workspace. A deck opens
// wherever focus is, which once streaming is usually OBS's workspace, not the one start_stream gave
// deck a.
func joinOtherDeck(deck string, window int64) error {
	other := otherDeck(deck)
	if !isRunning(other) {
		return nil
	}
	otherWindow, found, err := deckWindow(other)
	if err != nil || !found {
		return err
	}
	workspace, err := workspaceIndex(otherWindow.WorkspaceID)
	if err != nil {
		return err
	}
	return niri.Action("move-window-to-workspace", strconv.Itoa(workspace),
		"--window-id", strconv.FormatInt(window, 10), "--focus", "false")
}

// workspaceIndex is the index niri's actions take for a workspace; windows only report its id.
func workspaceIndex(id int64) (int, error) {
	var workspaces []struct {
		ID  int64 `json:"id"`
		Idx int   `json:"idx"`
	}
	if err := niri.JSON("workspaces", &workspaces); err != nil {
		return 0, err
	}
	for _, w := range workspaces {
		if w.ID == id {
			return w.Idx, nil
		}
	}
	return 0, fmt.Errorf("workspace %d is gone", id)
}

// --- helpers ---

func otherDeck(deck string) string {
	if deck == decks[0] {
		return decks[1]
	}
	return decks[0]
}

func isDeck(s string) bool { return s == decks[0] || s == decks[1] }

func isNumber(s string) bool {
	return s != "" && strings.Trim(s, "0123456789") == ""
}

// sleep waits for d unless ctx is cancelled first.
func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}
