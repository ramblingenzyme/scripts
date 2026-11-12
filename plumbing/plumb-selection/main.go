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
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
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

var pidFile = filepath.Join(runtimeDir(), "plumb-selection.pid")

func main() {
	log.SetFlags(log.Ltime)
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
	acquirePID()
	defer os.Remove(pidFile)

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
	pid, ok := runningPID()
	if !ok {
		log.Fatal("daemon not running")
	}
	if err := syscall.Kill(pid, syscall.SIGUSR1); err != nil {
		log.Fatal(err)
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
		log.Printf("%s has no text to plumb", sel)
		return
	}
	cmd := exec.Command(plumb, "-i")
	cmd.Stdin = bytes.NewReader(text)
	if out, err := cmd.CombinedOutput(); err != nil {
		log.Printf("plumb %s: %v: %s", sel, err, bytes.TrimSpace(out))
	}
}

func runtimeDir() string {
	if dir := os.Getenv("XDG_RUNTIME_DIR"); dir != "" {
		return dir
	}
	return os.TempDir()
}

func runningPID() (int, bool) {
	data, err := os.ReadFile(pidFile)
	if err != nil {
		return 0, false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		return 0, false
	}
	// Signal 0 delivers nothing; the kernel only checks the process exists.
	return pid, syscall.Kill(pid, 0) == nil
}

func acquirePID() {
	if pid, ok := runningPID(); ok {
		log.Fatalf("already running with PID %d", pid)
	}
	if err := os.WriteFile(pidFile, fmt.Appendf(nil, "%d\n", os.Getpid()), 0o644); err != nil {
		log.Fatal(err)
	}
}
