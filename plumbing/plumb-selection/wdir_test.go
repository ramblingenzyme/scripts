package main

import (
	"os/exec"
	"testing"
	"time"
)

// A shell that cd'd away from where its terminal started is where relative paths point. script(1)
// plays the terminal: it gives the shell a pty, so the shell has a foreground group to find.
func TestForegroundDirFollowsShellIntoPty(t *testing.T) {
	if _, err := exec.LookPath("script"); err != nil {
		t.Skip("needs script(1) from util-linux")
	}
	want := t.TempDir()
	term := exec.Command("script", "-qfc", "cd "+want+" && sleep 30", "/dev/null")
	term.Dir = "/"
	if err := term.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { term.Process.Kill(); term.Wait() })

	var got string
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if got = foregroundDir(term.Process.Pid); got == want {
			return
		}
	}
	t.Fatalf("foregroundDir = %q, want %q", got, want)
}
