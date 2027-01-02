package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/ramblingenzyme/scripts/internal/niri"
)

const (
	blackHold        = 15 * time.Second // viewers run about this far behind, so they see the video end
	obsTimeout       = 2 * time.Second
	stopTimeout      = 10 * time.Second
	stopPollInterval = 200 * time.Millisecond
)

// endAfter waits in the foreground for the live deck's current video or playlist to end, then ends the
// stream on black. It runs while you're asleep, so what can be checked is checked before waiting, and once the
// video has ended, a failed step never keeps the later ones from running.
func endAfter(ctx context.Context, playlist, hibernate bool) error {
	deck, err := requireLiveDeck()
	if err != nil {
		return err
	}
	if idle, err := get[bool](deck, "idle-active"); err != nil {
		return err
	} else if idle {
		return fmt.Errorf("deck %s has nothing playing to wait for", deck)
	}
	if err := requireStreaming(); err != nil {
		return err
	}
	if hibernate {
		if err := requireHibernate(); err != nil {
			return err
		}
	}
	if err := lockAfter(); err != nil {
		return err
	}
	signal.Ignore(syscall.SIGHUP) // closing the terminal mustn't leave the stream up all night

	what, then := "current video", ""
	if playlist {
		what = "playlist"
	}
	if hibernate {
		then = " and hibernating"
	}
	fmt.Printf("ending the stream%s after deck %s's %s; decks end-after --cancel calls it off\n", then, deck, what)

	deck, release, err := waitForLiveEnd(ctx, deck, playlist)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	err = errors.Join(err, stopOnBlack(ctx, deck, playlist, release))
	if hibernate && ctx.Err() == nil {
		if out, failed := exec.Command("loginctl", "hibernate").CombinedOutput(); failed != nil {
			err = errors.Join(err, fmt.Errorf("hibernate: %w: %s", failed, strings.TrimSpace(string(out))))
		}
	}
	return errors.Join(err, ctx.Err())
}

// waitForLiveEnd returns the deck whose video or playlist ended on air, held there until release,
// following swaps made meanwhile. If the live deck closes instead, that counts as its end, as nothing is left on air,
// unless another window has been cast.
func waitForLiveEnd(ctx context.Context, deck string, playlist bool) (string, func() error, error) {
	release, err := holdAtEnd(deck, playlist)
	if err != nil {
		return deck, release, err
	}
	for {
		onAir, err := waitForEnd(ctx, deck, playlist)
		switch {
		case ctx.Err() != nil:
			return deck, release, release()
		case err == nil && onAir != "" && onAir != deck:
			released := release()
			deck = onAir
			release, err = holdAtEnd(deck, playlist)
			if err := errors.Join(released, err); err != nil {
				return deck, release, err
			}
			continue
		case errors.Is(err, errDeckClosed):
			if !castShowsWindow() {
				return deck, release, nil
			}
		// With niri failing, the deck last seen on air is the best guess.
		case err != nil || onAir == deck:
			return deck, release, nil
		}
		// Another window is cast, so the stream goes on until a deck is back on air.
		select {
		case <-ctx.Done():
		case <-time.After(castPollInterval):
		}
	}
}

// castShowsWindow checks the window is still open, in case the cast keeps a closed one's id.
func castShowsWindow() bool {
	cast, err := niri.CastWindow()
	if err != nil || cast == 0 {
		return false
	}
	windows, err := niri.Windows()
	if err != nil {
		return false
	}
	for _, w := range windows {
		if w.ID == cast {
			return true
		}
	}
	return false
}

// stopOnBlack fades the deck to black, holds it, stops the stream and leaves the deck paused on its
// next video. Cancelled before the stop, it brings the deck back and leaves the stream up.
func stopOnBlack(ctx context.Context, deck string, playlist bool, release func() error) error {
	var err error
	if isRunning(deck) {
		var show func() error
		show, err = black(ctx, deck)
		defer func() {
			if isRunning(deck) {
				show()
				release()
			}
		}()
	}
	if sleep(ctx, blackHold) != nil {
		return ctx.Err()
	}
	err = errors.Join(err, stopStream())
	if isRunning(deck) {
		err = errors.Join(err, set(deck, "pause", true))
		if playlist {
			err = errors.Join(err, release()) // so a playlist that loops is cued from the top
		}
		err = errors.Join(err, cueNext(deck))
	}
	return err
}

// black fades the deck out and hides what brightness leaves lit, the title and subtitles. show undoes it.
func black(ctx context.Context, deck string) (show func() error, err error) {
	before := map[string]json.RawMessage{}
	show = func() error {
		var err error
		for property, value := range before {
			err = errors.Join(err, set(deck, property, value))
		}
		return err
	}
	for _, property := range []string{"brightness", "contrast", "volume", "osd-level", "sub-visibility"} {
		value, err := get[json.RawMessage](deck, property)
		if err != nil {
			return show, err
		}
		before[property] = value
	}
	volume, err := get[float64](deck, "volume")
	if err != nil {
		return show, err
	}
	return show, errors.Join(
		set(deck, "osd-level", 0),
		set(deck, "sub-visibility", false),
		fade(ctx, deck, volume, 1, 0),
		set(deck, "contrast", -100)) // brightness alone leaves faint coloured outlines on hard edges
}

// --- OBS ---

// askOBS sends one command to the obs-control plugin.
func askOBS(command string) (string, error) {
	conn, err := net.DialTimeout("unix", filepath.Join(runtimeDir, "obs-control.sock"), obsTimeout)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(obsTimeout))
	if _, err := fmt.Fprintln(conn, command); err != nil {
		return "", err
	}
	reply, err := bufio.NewReader(conn).ReadString('\n')
	return strings.TrimSpace(reply), err
}

func requireStreaming() error {
	state, err := askOBS("status")
	if err != nil {
		return fmt.Errorf("can't reach OBS's obs-control plugin; is OBS open, and started since ./install? %w", err)
	}
	if state != "live" {
		return errors.New("OBS isn't streaming")
	}
	return nil
}

// stopStream kills OBS if it can't be seen to stop, whatever the reason: staying live is worse.
func stopStream() error {
	askOBS("stop")
	for deadline := time.Now().Add(stopTimeout); time.Now().Before(deadline); time.Sleep(stopPollInterval) {
		if state, _ := askOBS("status"); state == "off" {
			return nil
		}
	}
	err := exec.Command("pkill", "-KILL", "-x", "obs").Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 { // none running, so nothing was live
		return nil
	}
	if err != nil {
		return fmt.Errorf("killing OBS: %w", err)
	}
	return fmt.Errorf("OBS didn't stop within %v, so it was killed", stopTimeout)
}

// requireHibernate fails unless logind would hibernate without asking for a password.
func requireHibernate() error {
	out, err := exec.Command("dbus-send", "--system", "--print-reply=literal", "--dest=org.freedesktop.login1",
		"/org/freedesktop/login1", "org.freedesktop.login1.Manager.CanHibernate").Output()
	if err != nil {
		return fmt.Errorf("asking logind about hibernating: %w", err)
	}
	if answer := strings.TrimSpace(string(out)); answer != "yes" {
		return fmt.Errorf("can't hibernate unattended: logind answers %q", answer)
	}
	return nil
}
