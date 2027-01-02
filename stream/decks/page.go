package main

import (
	"bytes"
	"cmp"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/ramblingenzyme/scripts/internal/instance"
)

//go:embed page.html
var page []byte

var pageAddress = cmp.Or(os.Getenv("DECKS_PAGE"), "0.0.0.0:8890") // the tests set their own

// pageCommands are the decks commands the page can run. It has no password, so otherwise it can only
// queue, reorder, remove and scrub.
var pageCommands = map[string]bool{
	"live a": true, "live b": true, "next a": true, "next b": true, "prev a": true, "prev b": true,
	"loop a on": true, "loop a off": true, "loop b on": true, "loop b off": true,
	"title a on": true, "title a off": true, "title b on": true, "title b off": true,
	"swap": true, "swap-after": true, "end-after": true, "end-after --hibernate": true,
	"end-after --playlist": true, "end-after --playlist --hibernate": true, "end-after --cancel": true,
}

// commandGrace is how long a command from the page has to fail. swap-after and end-after make their
// checks in this time, then run on until the video ends.
const commandGrace = 3 * time.Second

const scrubTimeout = 15 * time.Second // a web video may have to fetch the part first

// startPage serves the page for running the stream from bed, until this process exits. Like the
// viewer's, its failures are only notified.
func startPage() {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", servePage)
	mux.HandleFunc("GET /state", func(w http.ResponseWriter, _ *http.Request) { serveJSON(w, readState()) })
	mux.HandleFunc("GET /library", func(w http.ResponseWriter, _ *http.Request) { serveJSON(w, readLibrary()) })
	mux.HandleFunc("GET /still", func(w http.ResponseWriter, r *http.Request) { serveStill(w, r.FormValue("deck")) })
	mux.HandleFunc("POST /run", handleRun)
	mux.HandleFunc("POST /queue", handleQueue)
	mux.HandleFunc("POST /move", handleMove)
	mux.HandleFunc("POST /remove", handleRemove)
	mux.HandleFunc("POST /scrub", handleScrub)
	go func() {
		listener, err := net.Listen("tcp4", pageAddress)
		if err == nil {
			// Without this, any website open on the home network could end the stream.
			err = http.Serve(listener, http.NewCrossOriginProtection().Handler(mux))
		}
		notify("decks: the bed page failed", err.Error())
	}()
}

func servePage(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(page)
}

func serveJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(value)
}

func handleRun(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 100))
	if err != nil || !pageCommands[string(body)] {
		http.Error(w, "not a command the page can run", http.StatusBadRequest)
		return
	}
	reportFailure(w, runDetached(strings.Fields(string(body))))
}

func handleQueue(w http.ResponseWriter, r *http.Request) {
	deck := r.FormValue("deck")
	video, err := pageVideo(r)
	if err != nil || !isDeck(deck) {
		http.Error(w, cmp.Or(err, errors.New("no such deck")).Error(), http.StatusBadRequest)
		return
	}
	reportFailure(w, runDetached([]string{"queue", deck, video}))
}

func handleMove(w http.ResponseWriter, r *http.Request) {
	deck, from, to := r.FormValue("deck"), r.FormValue("from"), r.FormValue("to")
	if !isDeck(deck) || !isNumber(from) || !isNumber(to) {
		http.Error(w, "move needs a deck and two entries", http.StatusBadRequest)
		return
	}
	err := stillEntry(deck, from, r.FormValue("filename"))
	if err == nil {
		err = move(deck, from, to)
	}
	reportFailure(w, err)
}

func handleRemove(w http.ResponseWriter, r *http.Request) {
	deck, number := r.FormValue("deck"), r.FormValue("entry")
	if !isDeck(deck) || !isNumber(number) {
		http.Error(w, "remove needs a deck and an entry", http.StatusBadRequest)
		return
	}
	err := stillEntry(deck, number, r.FormValue("filename"))
	if err == nil {
		err = remove(deck, number)
	}
	reportFailure(w, err)
}

func handleScrub(w http.ResponseWriter, r *http.Request) {
	deck := r.FormValue("deck")
	at, err := strconv.ParseFloat(r.FormValue("at"), 64)
	if err != nil || !isDeck(deck) {
		http.Error(w, "scrub needs a deck and a time", http.StatusBadRequest)
		return
	}
	mode := "absolute+keyframes" // quick enough to follow a drag
	if r.FormValue("exact") != "" {
		mode = "absolute+exact"
	}
	if err := scrub(r.Context(), deck, at, mode); err != nil {
		reportFailure(w, err)
		return
	}
	serveStill(w, deck)
}

// reportFailure gives the page the reason to show, if there is one.
func reportFailure(w http.ResponseWriter, err error) {
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
	}
}

// pageVideo is the web link or library file a request queues. Any other path is refused, or anyone on
// the network could put any file here on the stream.
func pageVideo(r *http.Request) (string, error) {
	if file := r.FormValue("file"); file != "" {
		return libraryVideo(file)
	}
	link := strings.TrimSpace(r.FormValue("link"))
	parsed, err := url.Parse(link)
	if err != nil || parsed.Scheme != "http" && parsed.Scheme != "https" || parsed.Host == "" {
		return "", errors.New("that isn't a web link")
	}
	return link, nil
}

// stillEntry fails if the entry isn't the one the page showed there any more.
func stillEntry(deck, number, filename string) error {
	index, err := entryIndex(deck, number)
	if err != nil {
		return err
	}
	playlist, err := readPlaylist(deck)
	if err != nil {
		return err
	}
	if index >= len(playlist) || playlist[index].Filename != filename {
		return errors.New("the playlist changed meanwhile; try again")
	}
	return nil
}

// scrub seeks a deck that's off air. The page can be a second behind a swap, so it checks again here,
// or the stream would jump.
func scrub(ctx context.Context, deck string, at float64, mode string) error {
	onAir, err := liveDeck()
	if err != nil {
		return err
	}
	if deck == onAir {
		return fmt.Errorf("deck %s is on air now", deck)
	}
	ctx, cancel := context.WithTimeout(ctx, scrubTimeout)
	defer cancel()
	err = seek(ctx, deck, at, mode)
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("deck %s is still loading that part", deck)
	}
	return err
}

// serveStill sends the frame the deck is on.
func serveStill(w http.ResponseWriter, deck string) {
	if !isDeck(deck) {
		http.Error(w, "no such deck", http.StatusBadRequest)
		return
	}
	dir, err := os.MkdirTemp(runtimeDir, "decks-still-")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "still.jpg")
	if err := do(deck, "screenshot-to-file", path, "video"); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	still, err := os.ReadFile(path)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "no-store")
	w.Write(still)
}

// runDetached runs decks in its own session, as an end-after has to outlive OBS, and so this process,
// to hibernate. It returns the error of a command that fails within commandGrace; later ones are notified.
func runDetached(args []string) error {
	path, err := os.Executable()
	if err != nil {
		return err
	}
	var stderr bytes.Buffer
	command := exec.Command(path, args...)
	command.Stderr = &stderr
	command.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := command.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() {
		err := command.Wait()
		if err != nil {
			err = errors.New(cmp.Or(strings.TrimSpace(stderr.String()), err.Error()))
		}
		done <- err
	}()
	select {
	case err := <-done:
		return err
	case <-time.After(commandGrace):
		go func() {
			if err := <-done; err != nil {
				notify("decks "+strings.Join(args, " ")+" failed", err.Error())
			}
		}()
		return nil
	}
}

type pageState struct {
	Live    string               `json:"live"`    // the deck on air, or ""
	Stream  string               `json:"stream"`  // live, off, or "" when OBS doesn't answer
	Waiting string               `json:"waiting"` // the swap-after or end-after waiting, as it was run, or ""
	Decks   map[string]deckState `json:"decks"`   // the ones running
}

type deckState struct {
	Title    string  `json:"title"` // "" with nothing loaded
	Paused   bool    `json:"paused"`
	Position float64 `json:"position"`
	Duration float64 `json:"duration"` // 0 when unknown

	Playlist []playlistEntry `json:"playlist"`
	Looping  bool            `json:"looping"`

	ShowsTitle bool `json:"showsTitle"`
}

// readState leaves out what it can't read, such as a deck closing meanwhile; the page asks again soon.
func readState() pageState {
	state := pageState{Waiting: waitingAfter(), Decks: map[string]deckState{}}
	state.Live, _ = liveDeck()
	state.Stream, _ = askOBS("status")
	for _, deck := range decks {
		if !isRunning(deck) {
			continue
		}
		var s deckState
		s.Title, _ = get[string](deck, "media-title")
		s.Paused, _ = get[bool](deck, "pause")
		s.Position, _ = get[float64](deck, "time-pos")
		s.Duration, _ = get[float64](deck, "duration")
		s.Playlist, _ = readPlaylist(deck)
		s.Looping, _ = isLooping(deck)
		s.ShowsTitle, _ = showsTitle(deck)
		state.Decks[deck] = s
	}
	return state
}

// waitingAfter reads the command from the process holding the lock, so one run in a terminal shows too.
func waitingAfter() string {
	pid, err := instance.PID(afterLock)
	if err != nil {
		return ""
	}
	commandLine, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if err != nil {
		return ""
	}
	args := strings.Split(strings.TrimRight(string(commandLine), "\x00"), "\x00")
	return strings.Join(args[1:], " ")
}
