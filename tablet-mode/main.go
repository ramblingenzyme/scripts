package main

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const (
	deviceName = "Intel HID switches"
	display    = "eDP-1"
	stateFile  = "/tmp/tablet-mode-state.json"
	pidFile    = "/tmp/tablet-mode.pid"

	evSwitch     uint16 = 5
	swTabletMode uint16 = 1
)

// input_event layout on 64-bit Linux: {sec int64, usec int64, type u16, code u16, value s32}
type inputEvent struct {
	Sec   int64
	Usec  int64
	Type  uint16
	Code  uint16
	Value int32
}

var (
	inTabletMode  bool
	rotLocked     bool
	lastRotLocked bool
	rot8Proc      *exec.Cmd
	squeekProc    *exec.Cmd
)

func runningPID() (int, bool) {
	data, err := os.ReadFile(pidFile)
	if err != nil {
		return 0, false
	}
	var pid int
	if _, err := fmt.Sscanf(strings.TrimSpace(string(data)), "%d", &pid); err != nil {
		return 0, false
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		return 0, false
	}
	// Signal(0) doesn't deliver anything; the kernel just checks if the process exists and is reachable.
	return pid, proc.Signal(syscall.Signal(0)) == nil
}

func acquirePID() {
	if pid, ok := runningPID(); ok {
		log.Fatalf("already running with PID %d", pid)
	}
	if err := os.WriteFile(pidFile, fmt.Appendf(nil, "%d\n", os.Getpid()), 0644); err != nil {
		log.Printf("acquirePID: %v", err)
	}
}

func writeState() {
	data, _ := json.Marshal(map[string]bool{"tablet": inTabletMode, "locked": rotLocked})
	tmp, err := os.CreateTemp(filepath.Dir(stateFile), "*.tmp")
	if err != nil {
		log.Printf("writeState: %v", err)
		return
	}
	tmp.Write(data)
	tmp.Close()
	os.Rename(tmp.Name(), stateFile)
}

func killExisting() {
	exec.Command("pkill", "-x", "squeekboard").Run()
	exec.Command("pkill", "-x", "rot8").Run()
}

func cleanup() {
	if rot8Proc != nil {
		rot8Proc.Process.Signal(syscall.SIGTERM)
		rot8Proc.Wait()
	}
	if squeekProc != nil {
		squeekProc.Process.Signal(syscall.SIGTERM)
		squeekProc.Wait()
	}
	os.Remove(pidFile)
}

func run(name string, args ...string) {
	exec.Command(name, args...).Run()
}

func setRot8(enabled bool) {
	if rot8Proc != nil {
		rot8Proc.Process.Signal(syscall.SIGTERM)
		rot8Proc.Wait()
		rot8Proc = nil
	}
	if !enabled {
		return
	}
	log.Println("starting rot8")
	cmd := exec.Command("rot8", "--sleep", "1000", "--display", display, "--invert-y", "--threshold", "0.8")
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		log.Printf("rot8: %v", err)
		return
	}
	rot8Proc = cmd
}

func procAlive(cmd *exec.Cmd) bool {
	if cmd == nil || cmd.Process == nil {
		return false
	}
	return cmd.Process.Signal(syscall.Signal(0)) == nil
}

func ensureSqueekboard() {
	if procAlive(squeekProc) {
		return
	}
	log.Println("launching squeekboard")
	cmd := exec.Command("squeekboard")
	cmd.Env = append(os.Environ(), "GTK_THEME=Adwaita:dark")
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		log.Printf("squeekboard: %v", err)
		return
	}
	squeekProc = cmd
	go cmd.Wait() // reap so procAlive works correctly after exit
}

func gsettingsKeyboard(on bool) {
	run("gsettings", "set", "org.gnome.desktop.a11y.applications", "screen-keyboard-enabled", fmt.Sprintf("%t", on))
}

func enterTabletMode() {
	log.Println("entering tablet mode")
	inTabletMode = true
	rotLocked = lastRotLocked
	setRot8(!rotLocked)
	ensureSqueekboard()
	gsettingsKeyboard(true)
	run("dms", "ipc", "outputs", "setProfile", "tablet")
	writeState()
}

func exitTabletMode() {
	log.Println("exiting tablet mode")
	lastRotLocked = rotLocked
	inTabletMode = false
	rotLocked = false
	setRot8(false)
	gsettingsKeyboard(false)
	run("niri", "msg", "output", display, "transform", "normal")
	run("dms", "ipc", "outputs", "setProfile", "laptop")
	writeState()
}

func findDevice(name string) (string, error) {
	matches, _ := filepath.Glob("/sys/class/input/event*/device/name")
	for _, m := range matches {
		data, err := os.ReadFile(m)
		if err != nil {
			continue
		}
		if strings.TrimSpace(string(data)) != name {
			continue
		}
		for _, part := range strings.Split(m, "/") {
			if strings.HasPrefix(part, "event") {
				return "/dev/input/" + part, nil
			}
		}
	}
	return "", fmt.Errorf("device %q not found", name)
}

type eventKind int

const (
	evTablet eventKind = iota
	evToggle
)

type event struct {
	kind  eventKind
	value bool // only meaningful for evTablet
}

func readEvents(ch chan<- event) error {
	path, err := findDevice(deviceName)
	if err != nil {
		return err
	}
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open %s: %w", path, err)
	}
	defer f.Close()
	log.Printf("watching %s (%s)", path, deviceName)

	var ev inputEvent
	for {
		if err := binary.Read(f, binary.NativeEndian, &ev); err != nil {
			return fmt.Errorf("read: %w", err)
		}
		if ev.Type == evSwitch && ev.Code == swTabletMode {
			ch <- event{kind: evTablet, value: ev.Value != 0}
		}
	}
}

func main() {
	log.SetFlags(log.Ltime)

	acquirePID()
	killExisting()
	writeState()

	events := make(chan event, 8)

	sigs := make(chan os.Signal, 4)
	signal.Notify(sigs, syscall.SIGUSR1, syscall.SIGTERM, syscall.SIGINT)
	go func() {
		for sig := range sigs {
			switch sig {
			case syscall.SIGUSR1:
				events <- event{kind: evToggle}
			default:
				cleanup()
				os.Exit(0)
			}
		}
	}()

	go func() {
		for {
			if err := readEvents(events); err != nil {
				log.Printf("reader: %v, restarting in 2s", err)
			}
			time.Sleep(2 * time.Second)
		}
	}()

	for ev := range events {
		switch ev.kind {
		case evTablet:
			if ev.value {
				enterTabletMode()
			} else {
				exitTabletMode()
			}
		case evToggle:
			if !inTabletMode {
				log.Println("rotation lock toggled outside tablet mode, ignoring")
				continue
			}
			rotLocked = !rotLocked
			log.Printf("rotation %s", map[bool]string{true: "locked", false: "unlocked"}[rotLocked])
			setRot8(!rotLocked)
			writeState()
		}
	}
}
