package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/ramblingenzyme/scripts/internal/niri"
)

// focusedDir is the directory relative paths in a plumbed selection most likely mean: the cwd of
// whatever runs in the focused terminal's foreground, or of the focused window itself. It's ""
// when none can be found, which leaves plumb to send its own cwd.
//
// Absolute paths don't depend on it: the plumber uses data starting with / as is.
func focusedDir() string {
	w, err := niri.FocusedWindow()
	if err != nil || w == nil || w.PID == 0 {
		return ""
	}
	return foregroundDir(w.PID)
}

// foregroundDir walks from a terminal's PID to the job in the foreground of its tty, so a shell
// that cd'd, or nvim started from it, wins over the terminal's own cwd (wherever it was spawned).
// Any process that isn't a terminal falls through to its own cwd.
func foregroundDir(pid int) string {
	for _, child := range children(pid) {
		if tpgid, err := foregroundGroup(child); err == nil {
			// The group leader may have exited, leaving the rest of a pipeline: then the shell's
			// cwd is the best left.
			for _, p := range []int{tpgid, child} {
				if dir := cwd(p); dir != "" {
					return dir
				}
			}
		}
	}
	return cwd(pid)
}

func children(pid int) []int {
	// Children are listed per thread of the parent, and a terminal may fork from any of them.
	files, _ := filepath.Glob(fmt.Sprintf("/proc/%d/task/*/children", pid))
	var pids []int
	for _, f := range files {
		b, _ := os.ReadFile(f)
		for field := range strings.FieldsSeq(string(b)) {
			if p, err := strconv.Atoi(field); err == nil {
				pids = append(pids, p)
			}
		}
	}
	return pids
}

// foregroundGroup is the foreground process group of pid's controlling tty, from /proc/pid/stat.
func foregroundGroup(pid int) (int, error) {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0, err
	}
	// The command name in parens can hold spaces and parens, so fields are counted after the last
	// ")": state ppid pgrp session tty_nr tpgid.
	fields := strings.Fields(string(b[strings.LastIndexByte(string(b), ')')+1:]))
	if len(fields) < 6 {
		return 0, fmt.Errorf("short /proc/%d/stat", pid)
	}
	tpgid, err := strconv.Atoi(fields[5])
	if err != nil || tpgid <= 0 {
		return 0, fmt.Errorf("pid %d has no controlling tty", pid)
	}
	return tpgid, nil
}

// cwd is "" when the process is gone or its directory was deleted.
func cwd(pid int) string {
	dir, err := os.Readlink(fmt.Sprintf("/proc/%d/cwd", pid))
	if err != nil {
		return ""
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return ""
	}
	return dir
}
