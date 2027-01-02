package main

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"time"

	"github.com/ramblingenzyme/scripts/internal/instance"
	"github.com/ramblingenzyme/scripts/internal/rofi"
)

const (
	deckPollInterval = 2 * time.Second
	lockPollInterval = 250 * time.Millisecond // short, as videos plumbed between listeners miss the decks
)

// startListener runs decks listen detached. If a listener is already running, the new one finds the
// port locked and exits.
func startListener() {
	path, err := os.Executable()
	if err == nil {
		listener := exec.Command(path, "listen")
		listener.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err = listener.Start(); err == nil {
			go listener.Wait() // reaped, as a listener that opens a deck outlives the one it starts here
		}
	}
	if err != nil { // not returned: the deck is open and can still take its videos
		notify("decks: listen failed", err.Error())
	}
}

// listenWhile listens until process pid exits, first waiting out any listener already running: one
// started by opening a deck stops with the decks, which may be long before pid does. The viewer and
// the page run throughout, rather than with whichever listener has the port, as changing over would cut
// them off.
func listenWhile(ctx context.Context, pid int) error {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	startViewer(ctx)
	startPage()
	done := exited(pid)
	for !done() {
		if err := listen(ctx, done); !errors.Is(err, instance.ErrRunning) {
			return err
		}
		if err := sleep(ctx, lockPollInterval); err != nil {
			return err
		}
	}
	return nil
}

// listen queues every video plumbed to the video port until done, asked every deckPollInterval,
// reports true. While it holds the port, the plumber delivers there instead of running the rule's
// fallback.
func listen(ctx context.Context, done func() bool) error {
	// The plumber copies a message to every reader of a port, so a second handler of video, decks or
	// not, would act on everything twice. Hence a lock named for the port.
	if err := instance.Lock("plumb-video"); err != nil {
		return fmt.Errorf("handling the video port: %w", err)
	}

	ctx, stop := context.WithCancelCause(ctx)
	finished := errors.New("done listening")
	go func() {
		for !done() {
			if sleep(ctx, deckPollInterval) != nil {
				return
			}
		}
		stop(finished)
	}()

	read := exec.CommandContext(ctx, "/usr/lib/plan9/bin/9p", "read", "plumb/video")
	// Killed with the listener: an orphaned reader would hold the port open and swallow every video.
	read.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM}
	read.Stderr = os.Stderr
	out, err := read.StdoutPipe()
	if err != nil {
		return err
	}
	if err := read.Start(); err != nil {
		return err
	}
	messages := bufio.NewReader(out)
	for {
		video, err := readPlumbData(messages)
		if err != nil {
			break
		}
		if err := queuePlumbed(ctx, video); err != nil {
			notify("decks: queue failed", err.Error())
		}
	}
	err = read.Wait()
	if errors.Is(context.Cause(ctx), finished) {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	err = fmt.Errorf("reading plumb/video: %w", cmp.Or(err, io.ErrUnexpectedEOF))
	// Run detached, so stderr is gone; without this, plumbed videos would quietly fall back to mpv.
	notify("decks listen stopped", err.Error())
	return err
}

// decksQuit is done once both decks have quit. Until a deck has run it waits, so a listener started
// before them can be what opens the first.
func decksQuit() func() bool {
	seen := false
	return func() bool {
		running := isRunning(decks[0]) || isRunning(decks[1])
		seen = seen || running
		return seen && !running
	}
}

// exited is done once process pid is gone, whatever the decks do.
func exited(pid int) func() bool {
	return func() bool { return syscall.Kill(pid, 0) != nil }
}

// pick asks in rofi which deck gets what message names, preselecting the likely one, and returns the
// deck or whichever of the others was picked.
func pick(ctx context.Context, message string, others ...string) (string, error) {
	onAir, err := liveDeck()
	if err != nil {
		return "", err
	}
	// Suggest the off-air deck only once it's open: with one deck in use, append to the live one rather
	// than launching a second. Before the first `decks live`, a is the deck start_stream puts on air.
	suggested := cmp.Or(onAir, decks[0])
	if isRunning(otherDeck(suggested)) {
		suggested = otherDeck(suggested)
	}
	choices := append([]string{suggested, otherDeck(suggested)}, others...)
	labels := make([]string, len(choices))
	for i, choice := range choices {
		labels[i] = choiceLabel(choice, onAir)
	}

	picked, err := rofi.Pick(ctx, "queue", message, labels)
	if err != nil {
		return "", err
	}
	return choices[picked], nil
}

func queuePlumbed(ctx context.Context, video string) error {
	deck, err := pick(ctx, video, "mpv")
	if errors.Is(err, rofi.ErrCancelled) {
		return nil
	}
	if err != nil {
		return err
	}
	if deck == "mpv" {
		openInMPV(video)
		return nil
	}
	if err := load(ctx, deck, false, []string{video}); err != nil {
		return err
	}
	count, _ := get[int](deck, "playlist-count")
	notify(fmt.Sprintf("queued on %s (%d in playlist)", deck, count), video)
	return nil
}

func choiceLabel(choice, onAir string) string {
	switch {
	case choice == "mpv":
		return "mpv window"
	case !isRunning(choice):
		return choice + " · not open"
	}
	state := "off air"
	if choice == onAir {
		state = "live"
	}
	count, _ := get[int](choice, "playlist-count")
	return fmt.Sprintf("%s · %s · %d in playlist", choice, state, count)
}

// openInMPV does what the plumbing rule's fallback would have, had no listener held the port.
func openInMPV(video string) {
	cmd := exec.Command("mpv", "--force-window=immediate", video)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		notify("decks: mpv failed", err.Error())
		return
	}
	go cmd.Wait()
}

// readPlumbData reads one plumb message and returns its data. The format is six newline-ended
// header lines (src, dst, wdir, type, attr, ndata), then exactly ndata bytes with no terminator.
func readPlumbData(r *bufio.Reader) (string, error) {
	var ndata string
	for range 6 {
		line, err := r.ReadString('\n')
		if err != nil {
			return "", err
		}
		ndata = line[:len(line)-1]
	}
	n, err := strconv.Atoi(ndata)
	if err != nil {
		return "", fmt.Errorf("plumb message: bad ndata %q", ndata)
	}
	data := make([]byte, n)
	if _, err := io.ReadFull(r, data); err != nil {
		return "", err
	}
	return string(data), nil
}

func notify(summary, body string) {
	exec.Command("notify-send", "-a", "decks", summary, body).Run()
}
