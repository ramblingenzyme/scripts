package main

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// Every program the daemon runs is a fake on PATH, and the state file is a scratch one, so the real
// screen, keyboard and DMS plugin are never touched.
func TestTabletSession(t *testing.T) {
	scratch := t.TempDir()
	for name, body := range map[string]string{
		"rot8": "exec sleep 60", "squeekboard": "exec sleep 60", "gsettings": "", "dms": "", "niri": "",
	} {
		if err := os.WriteFile(filepath.Join(scratch, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", scratch+":"+os.Getenv("PATH"))
	stateFile = filepath.Join(scratch, "state.json")
	inTabletMode, rotLocked = false, false // left over from an earlier run under -count
	t.Cleanup(func() { rot8.stop(); squeekboard.stop() })

	check := func(when, state string, rotating bool) {
		t.Helper()
		if got, _ := os.ReadFile(stateFile); string(got) != state {
			t.Errorf("%s: state %s, want %s", when, got, state)
		}
		if rot8.alive() != rotating {
			t.Errorf("%s: rot8 running is %v, want %v", when, rot8.alive(), rotating)
		}
	}

	enterTabletMode()
	check("entered", `{"locked":false,"tablet":true}`, true)
	toggleRotationLock()
	check("locked", `{"locked":true,"tablet":true}`, false)
	exitTabletMode()
	check("left", `{"locked":false,"tablet":false}`, false)
	toggleRotationLock()
	check("toggled outside tablet mode", `{"locked":false,"tablet":false}`, false)

	keyboard := squeekboard
	enterTabletMode()
	check("entered again, still locked", `{"locked":true,"tablet":true}`, false)
	if squeekboard != keyboard {
		t.Error("squeekboard was restarted while still running")
	}

	keyboard.process.Signal(syscall.SIGKILL)
	select {
	case <-keyboard.exited:
	case <-time.After(5 * time.Second):
		t.Fatal("squeekboard wasn't reaped after dying")
	}
	enterTabletMode()
	if squeekboard == keyboard || !squeekboard.alive() {
		t.Error("squeekboard wasn't relaunched after dying")
	}

	pid := squeekboard.process.Pid
	squeekboard.stop()
	if syscall.Kill(pid, 0) == nil {
		t.Error("squeekboard outlived stop")
	}
}
