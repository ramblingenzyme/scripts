// Package instance keeps a program to one running copy, and lets other processes signal that copy.
//
// The PID file is held under an flock for the life of the process, so it can't go stale: the kernel
// drops the lock when the holder dies, however it dies. A bare PID file outlives a crash, and once
// its PID is reused, signalling it hits an unrelated process.
package instance

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

var (
	ErrRunning    = errors.New("already running")
	ErrNotRunning = errors.New("not running")
)

// held keeps each locked file reachable: a garbage-collected *os.File is closed, releasing its lock.
var held []*os.File

// Path is name's PID file, $XDG_RUNTIME_DIR/name.pid. Outside Go, `pkill -F path -L` signals the
// running copy and fails, rather than guessing, when there is none.
func Path(name string) string {
	return filepath.Join(cmp.Or(os.Getenv("XDG_RUNTIME_DIR"), os.TempDir()), name+".pid")
}

// Lock makes this process name's running copy until it exits, or returns ErrRunning if another
// process already is.
func Lock(name string) error {
	f, err := os.OpenFile(Path(name), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		defer f.Close()
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return err
		}
		if pid, err := readPID(f); err == nil {
			return fmt.Errorf("%w as PID %d", ErrRunning, pid)
		}
		return ErrRunning
	}
	if err := f.Truncate(0); err != nil {
		f.Close()
		return err
	}
	if _, err := f.WriteAt(fmt.Appendf(nil, "%d\n", os.Getpid()), 0); err != nil {
		f.Close()
		return err
	}
	held = append(held, f)
	return nil
}

// Signal sends sig to name's running copy, or returns ErrNotRunning if there is none.
func Signal(name string, sig syscall.Signal) error {
	pid, err := PID(name)
	if err != nil {
		return err
	}
	return syscall.Kill(pid, sig)
}

// PID is name's running copy, or ErrNotRunning if there is none.
func PID(name string) (int, error) {
	f, err := os.Open(Path(name))
	if errors.Is(err, fs.ErrNotExist) {
		return 0, ErrNotRunning
	}
	if err != nil {
		return 0, err
	}
	defer f.Close()
	// A shared lock is only granted while nobody holds the exclusive one; closing f drops it again.
	err = syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB)
	if err == nil {
		return 0, ErrNotRunning
	}
	if !errors.Is(err, syscall.EWOULDBLOCK) {
		return 0, err
	}
	return readPID(f)
}

func readPID(f *os.File) (int, error) {
	data, err := io.ReadAll(io.NewSectionReader(f, 0, 32))
	if err != nil {
		return 0, err
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		// Locked but empty: the holder hasn't written its PID yet.
		return 0, fmt.Errorf("%s: no PID yet", f.Name())
	}
	return pid, nil
}
