package instance

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestLockAndSignal(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())

	if err := Signal("daemon", 0); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("before Lock: got %v, want ErrNotRunning", err)
	}
	if err := Lock("daemon"); err != nil {
		t.Fatal(err)
	}
	// flock conflicts between separate opens even within one process, so this stands in for a
	// second copy of the program.
	err := Lock("daemon")
	if !errors.Is(err, ErrRunning) || !strings.Contains(err.Error(), fmt.Sprint(os.Getpid())) {
		t.Fatalf("second Lock: got %v, want ErrRunning naming PID %d", err, os.Getpid())
	}
	if err := Signal("daemon", 0); err != nil {
		t.Fatalf("Signal to the running copy: %v", err)
	}
}

// The bug this package exists for: a PID file left behind by a dead process must not be signalled.
func TestDeadHolderIsNotRunning(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	path := Path("daemon")

	// A holder that writes its PID under the lock, like Lock does, then dies.
	holder := exec.Command("flock", "-n", path, "sh", "-c", `echo $$ > "$0"; exec sleep 30`, path)
	holder.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := holder.Start(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for Signal("daemon", 0) != nil {
		if time.Now().After(deadline) {
			t.Fatal("holder never took the lock")
		}
		time.Sleep(20 * time.Millisecond)
	}
	syscall.Kill(-holder.Process.Pid, syscall.SIGKILL) // the group: flock's child holds the lock too
	holder.Wait()

	deadline = time.Now().Add(5 * time.Second)
	for {
		err := Signal("daemon", 0)
		if errors.Is(err, ErrNotRunning) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("after the holder died: got %v, want ErrNotRunning", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := Lock("daemon"); err != nil {
		t.Fatalf("Lock after the holder died: %v", err)
	}
}
