package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAsk(t *testing.T) {
	fakes := t.TempDir()
	t.Setenv("PATH", fakes+":"+os.Getenv("PATH"))
	streams := []stream{{PID: 11}, {PID: 22}}
	for _, c := range []struct {
		what, rofi string
		pid        int
		fails      bool
	}{
		{"second stream", "echo 1", 22, false},
		{"no audio", "echo 2", 0, false},
		{"Escape", "exit 1", 0, false},
		{"rofi can't open", "exit 2", 0, true},
		{"past the list", "echo 3", 0, true},
	} {
		body := "#!/bin/sh\ncat > /dev/null\n" + c.rofi + "\n"
		if err := os.WriteFile(filepath.Join(fakes, "rofi"), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
		if pid, err := ask(streams); pid != c.pid || (err != nil) != c.fails {
			t.Errorf("%s: got %d, %v", c.what, pid, err)
		}
	}
}
