// Command plumb-selection sends whichever Wayland selection changed last to the plan9port plumber:
// the highlighted text (primary) or the clipboard.
//
//	plumb-selection        run the daemon
//	plumb-selection send   plumb the newest selection
//
// Wayland doesn't say which selection changed last, and neither clears when its highlight goes away,
// so preferring primary whenever it's non-empty plumbs stale text after a right-click "Copy Link".
// The daemon watches both with wl-paste and remembers.
package main

import (
	"bufio"
	"bytes"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/ramblingenzyme/scripts/internal/instance"
)

type selection int

const (
	clipboard selection = iota
	primary
)

var (
	selectionNames = [...]string{clipboard: "clipboard", primary: "primary"}
	wlPasteFlags   = [...][]string{clipboard: nil, primary: {"-p"}}
)

func (s selection) String() string { return selectionNames[s] }

const (
	plumb = "/usr/lib/plan9/bin/plumb"
	// A changed-while-down selection is caught by the hash comparison, so the delay only has to
	// stop a wl-paste that can't start (no compositor yet) from spinning.
	restartDelay = time.Second
)

func main() {
	log.SetFlags(0) // svlogd timestamps each line
	switch {
	case len(os.Args) == 1:
		daemon()
	case len(os.Args) == 2 && os.Args[1] == "send":
		send()
	default:
		fmt.Fprintln(os.Stderr, "usage: plumb-selection [send]")
		os.Exit(2)
	}
}

func daemon() {
	if err := instance.Lock("plumb-selection"); err != nil {
		log.Fatal(err)
	}

	reports := make(chan report)
	go watch(clipboard, reports)
	go watch(primary, reports)

	sigs := make(chan os.Signal, 4)
	signal.Notify(sigs, syscall.SIGUSR1, syscall.SIGTERM, syscall.SIGINT)

	t := newTracker()
	for {
		select {
		case r := <-reports:
			t.see(r)
		case sig := <-sigs:
			if sig != syscall.SIGUSR1 {
				return // the watchers get SIGTERM through Pdeathsig
			}
			plumbSelection(t.newest)
		}
	}
}

func send() {
	if err := instance.Signal("plumb-selection", syscall.SIGUSR1); err != nil {
		log.Fatalf("daemon: %v", err)
	}
}

// report is one line from a selection's watcher.
type report struct {
	sel selection
	// fresh marks a watcher's first report, which wl-paste sends on start: the selection as it is
	// now, not necessarily a change.
	fresh bool
	state string // wl-paste's $CLIPBOARD_STATE: data, nil, clear or sensitive
	hash  string
}

type tracker struct {
	newest selection
	hashes map[selection]string
}

func newTracker() *tracker {
	// Before anything changes, assume a highlight: highlight-then-plumb is the gesture this is for.
	return &tracker{newest: primary, hashes: map[selection]string{}}
}

func (t *tracker) see(r report) {
	previous, known := t.hashes[r.sel]
	t.hashes[r.sel] = r.hash
	// A fresh report whose hash moved means the selection changed while its watcher was down.
	changed := !r.fresh || (known && r.hash != previous)
	// Only real data counts: a cleared selection has nothing to plumb, and a password manager's
	// sensitive copy must never reach the plumber.
	if changed && r.state == "data" {
		t.newest = r.sel
	}
}

// watch keeps a wl-paste watcher running for sel, restarting it whenever it exits.
func watch(sel selection, reports chan<- report) {
	for {
		err := runWatcher(sel, reports)
		log.Printf("%s watcher exited: %v; restarting", sel, err)
		time.Sleep(restartDelay)
	}
}

func runWatcher(sel selection, reports chan<- report) error {
	args := slices.Concat(wlPasteFlags[sel], []string{"--watch", "sh", "-c", `echo "$CLIPBOARD_STATE $(sha256sum)"`})
	cmd := exec.Command("wl-paste", args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM} // no orphaned watchers if the daemon is killed
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	lines := bufio.NewScanner(out)
	for fresh := true; lines.Scan(); fresh = false {
		fields := strings.Fields(lines.Text()) // "<state> <sha256> -"
		if len(fields) < 2 {
			continue
		}
		reports <- report{sel: sel, fresh: fresh, state: fields[0], hash: fields[1]}
	}
	return cmd.Wait()
}

func plumbSelection(sel selection) {
	text, err := exec.Command("wl-paste", slices.Concat(wlPasteFlags[sel], []string{"--no-newline", "--type", "text"})...).Output()
	if err != nil || len(text) == 0 {
		fail(fmt.Sprintf("%s has no text to plumb", sel), "")
		return
	}
	text = expandTilde(text)
	args := []string{"-i"}
	if dir := focusedDir(); dir != "" {
		args = append(args, "-w", dir)
	}
	cmd := exec.Command(plumb, args...)
	cmd.Stdin = bytes.NewReader(text)
	if out, err := cmd.CombinedOutput(); err != nil {
		fail(fmt.Sprintf("can't plumb %s", sel), fmt.Sprintf("%s\n%v: %s", excerpt(text), err, bytes.TrimSpace(out)))
	}
}

// fail logs, and notifies too: the daemon's stderr goes nowhere anyone looks, so without it a
// keypress that plumbs nothing looks like one that's slow.
func fail(summary, body string) {
	log.Printf("%s: %s", summary, body)
	exec.Command("notify-send", "-a", "plumb-selection", summary, body).Run()
}

const excerptLen = 80 // runes: about a notification's width

// expandTilde resolves a leading ~ to $HOME. The plumber's path resolver (absolute() in match.c)
// only recognizes / as the start of an absolute path, so ~/... becomes <wdir>/~/... and stat fails.
func expandTilde(path []byte) []byte {
	home := os.Getenv("HOME")
	if home == "" {
		return path
	}
	if len(path) == 1 && path[0] == '~' {
		return []byte(home)
	}
	if len(path) > 1 && path[0] == '~' && path[1] == '/' {
		b := make([]byte, 0, len(home)+len(path)-1)
		b = append(b, home...)
		b = append(b, path[1:]...)
		return b
	}
	return path
}

// excerpt is text on one line, cut to excerptLen, so a multi-line selection doesn't fill the
// notification.
func excerpt(text []byte) string {
	r := []rune(strings.Join(strings.Fields(string(text)), " "))
	if len(r) > excerptLen {
		return string(r[:excerptLen]) + "…"
	}
	return string(r)
}
