package main

import (
	"bytes"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/ramblingenzyme/scripts/internal/niri"
)

// onCastChange signals changed for each cast event in niri's event stream, which opens with the
// current casts, until the stream ends. The events are only a cue to ask niri for the casts again:
// CastStopped carries just a stream ID, so working from the events alone would mean tracking every
// cast.
func onCastChange(changed chan<- struct{}) error {
	isCast := func(line []byte) bool { return bytes.HasPrefix(line, []byte(`{"Cast`)) }
	return watch(changed, isCast, "niri", "msg", "--json", "event-stream")
}

// windowPID is the PID niri reports for the window, 0 if it has none (or it closed).
func windowPID(window int64) (int, error) {
	windows, err := niri.Windows()
	if err != nil {
		return 0, err
	}
	for _, w := range windows {
		if w.ID == window {
			return w.PID, nil
		}
	}
	return 0, nil
}

// descendsFrom reports whether pid is the process or one of its descendants. Programs built on
// Chromium's engine, like Chromium, Electron apps, and qutebrowser through QtWebEngine, play audio
// from a child audio-service process, not the one owning the window.
func descendsFrom(pid, process int) bool {
	for pid > 1 {
		if pid == process {
			return true
		}
		stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
		if err != nil {
			return false
		}
		// The command name in parens can hold spaces and parens, so fields are counted after the
		// last ")": state ppid.
		fields := strings.Fields(string(stat[bytes.LastIndexByte(stat, ')')+1:]))
		if len(fields) < 2 {
			return false
		}
		pid, _ = strconv.Atoi(fields[1])
	}
	return false
}

func isXWayland(pid int) bool {
	comm, _ := os.ReadFile(fmt.Sprintf("/proc/%d/comm", pid))
	return strings.HasPrefix(string(comm), "xwayland")
}
