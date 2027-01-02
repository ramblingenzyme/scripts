package main

import (
	"context"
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
	// "always" holds the current video's last frame instead of rolling into the next one on air.
	// It stays until the swap and cue are done: restored earlier, mpv can advance on its own.
	if err := set(deck, "keep-open", "always"); err != nil {
		return err
	}
	defer func() {
		if isRunning(deck) {
			err = errors.Join(err, set(deck, "keep-open", "yes"))
		}
	}()

	onAir, err := waitForEnd(ctx, deck)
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

// waitForEnd blocks until the deck's current video ends or the other deck goes live, and returns the
// deck on air then. It fails with errDeckClosed if the deck closes first.
func waitForEnd(ctx context.Context, deck string) (string, error) {
	for {
		tick, cancel := context.WithTimeout(ctx, castPollInterval)
		ended, _ := waitForEOF(tick, deck) // its failures are the deck closing, checked below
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
