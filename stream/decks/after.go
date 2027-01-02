package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"syscall"
	"time"

	"github.com/ramblingenzyme/scripts/internal/instance"
)

const castPollInterval = time.Second

var errDeckClosed = errors.New("closed")

const afterLock = "decks-after"

// lockAfter allows one swap-after or end-after at a time: both act on the same video ending.
func lockAfter() error {
	if err := instance.Lock(afterLock); err != nil {
		return fmt.Errorf("a swap-after or end-after is waiting; decks end-after --cancel calls it off: %w", err)
	}
	return nil
}

// swapAfter waits in the foreground; kill it or run end-after --cancel to cancel.
func swapAfter(ctx context.Context) (err error) {
	deck, err := requireLiveDeck()
	if err != nil {
		return err
	}
	if err := lockAfter(); err != nil {
		return err
	}
	release, err := holdAtEnd(deck, false)
	if err != nil {
		return err
	}
	// Only once the swap and cue are done: released earlier, mpv can advance on its own.
	defer func() { err = errors.Join(err, release()) }()

	onAir, err := waitForEnd(ctx, deck, false)
	if err != nil || onAir != deck { // else swapped by hand while waiting
		return err
	}
	if err := live(ctx, otherDeck(deck), false); err != nil { // the video finished; nothing went out faded
		return err
	}
	return cueNext(deck)
}

func cancelAfter() error {
	err := instance.Signal(afterLock, syscall.SIGTERM)
	if errors.Is(err, instance.ErrNotRunning) {
		return errors.New("nothing is waiting for the video to end")
	}
	return err
}

// holdAtEnd has the deck stop on the last frame of its current video, or of its playlist, where it would
// have rolled on to the next or looped. release undoes it.
func holdAtEnd(deck string, playlist bool) (release func() error, err error) {
	property, held, usual := "keep-open", "always", json.RawMessage(`"yes"`)
	if playlist {
		property, held = "loop-playlist", "no"
		if usual, err = get[json.RawMessage](deck, property); err != nil {
			return func() error { return nil }, err
		}
	}
	release = func() error {
		if !isRunning(deck) {
			return nil
		}
		return set(deck, property, usual)
	}
	return release, set(deck, property, held)
}

// waitForEnd blocks until the deck's current video or playlist ends or the other deck goes live, and
// returns the deck on air then. It fails with errDeckClosed if the deck closes first.
func waitForEnd(ctx context.Context, deck string, playlist bool) (string, error) {
	for {
		tick, cancel := context.WithTimeout(ctx, castPollInterval)
		ended, _ := waitForEOF(tick, deck) // its failures are the deck closing, checked below
		if playlist {
			ended = playlistEnded(deck)
		}
		onAir, err := liveDeck()
		switch {
		case ctx.Err() != nil:
			cancel()
			return "", ctx.Err()
		case ended, err == nil && onAir != "" && onAir != deck:
			cancel()
			return onAir, err
		case !isRunning(deck):
			cancel()
			return "", fmt.Errorf("deck %s %w", deck, errDeckClosed)
		}
		<-tick.Done()
		cancel()
	}
}

func playlistEnded(deck string) bool {
	// mpv goes idle instead of holding a frame if the last entry won't open, such as a dead link.
	if idle, err := get[bool](deck, "idle-active"); err == nil && idle {
		return true
	}
	// The position first: eof-reached can be true for a moment between entries.
	position, positionErr := get[int](deck, "playlist-pos")
	count, countErr := get[int](deck, "playlist-count")
	ended, endedErr := get[bool](deck, "eof-reached")
	return errors.Join(positionErr, countErr, endedErr) == nil && position == count-1 && ended
}
