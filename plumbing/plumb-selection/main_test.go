package main

import (
	"os"
	"testing"
)

func TestExpandTilde(t *testing.T) {
	os.Setenv("HOME", "/home/tester")
	defer os.Unsetenv("HOME")
	tests := []struct {
		in, want string
	}{
		{"~/src/foo.go", "/home/tester/src/foo.go"},
		{"~", "/home/tester"},
		{"/abs/path", "/abs/path"},
		{"relative", "relative"},
		{"~user/x", "~user/x"},
		{"a~b", "a~b"},
	}
	for _, tt := range tests {
		got := string(expandTilde([]byte(tt.in)))
		if got != tt.want {
			t.Errorf("expandTilde(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestTrackerPicksNewestSelection(t *testing.T) {
	data := func(sel selection, fresh bool, hash string) report {
		return report{sel: sel, fresh: fresh, state: "data", hash: hash}
	}
	steps := []struct {
		name   string
		report report
		want   selection
	}{
		{"startup reports aren't changes", data(clipboard, true, "link"), primary},
		{"", data(primary, true, "word"), primary},
		{"right-click copy link", data(clipboard, false, "link2"), clipboard},
		{"highlight", data(primary, false, "word2"), primary},
		{"clipboard watcher restarts, nothing changed", data(clipboard, true, "link2"), primary},
		{"clipboard changed while its watcher was down", data(clipboard, true, "link3"), clipboard},
		{"primary cleared", report{sel: primary, state: "nil", hash: "empty"}, clipboard},
		{"password manager copy", report{sel: primary, state: "sensitive", hash: "secret"}, clipboard},
	}
	tr := newTracker()
	for _, s := range steps {
		tr.see(s.report)
		if tr.newest != s.want {
			t.Fatalf("%s: newest = %s, want %s", s.name, tr.newest, s.want)
		}
	}
}
