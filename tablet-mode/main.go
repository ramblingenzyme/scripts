package main

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/ramblingenzyme/scripts/internal/instance"
)

const (
	deviceName = "Intel HID switches"
	display    = "eDP-1"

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
	stateFile = "/tmp/tablet-mode-state.json"

	inTabletMode bool
	rotLocked    bool // kept while out of tablet mode, for the next time it's entered
	rot8         *child
	squeekboard  *child
)

func writeState() {
	data, _ := json.Marshal(map[string]bool{"tablet": inTabletMode, "locked": inTabletMode && rotLocked})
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

// child is a program reaped by a single goroutine as soon as it exits, whether stopped or on its own.
type child struct {
	process *os.Process
	exited  chan struct{}
}

// start returns nil if the program can't start.
func start(cmd *exec.Cmd) *child {
	log.Printf("starting %s", cmd.Args[0])
	if err := cmd.Start(); err != nil {
		log.Printf("%s: %v", cmd.Args[0], err)
		return nil
	}
	c := &child{cmd.Process, make(chan struct{})}
	go func() {
		cmd.Wait()
		close(c.exited)
	}()
	return c
}

func (c *child) alive() bool {
	if c == nil {
		return false
	}
	select {
	case <-c.exited:
		return false
	default:
		return true
	}
}

func (c *child) stop() {
	if c == nil {
		return
	}
	c.process.Signal(syscall.SIGTERM)
	<-c.exited
}

func run(name string, args ...string) {
	exec.Command(name, args...).Run()
}

func setRot8(enabled bool) {
	rot8.stop()
	rot8 = nil
	if enabled {
		rot8 = start(exec.Command("rot8", "--sleep", "1000", "--display", display, "--invert-y", "--threshold", "0.8"))
	}
}

func ensureSqueekboard() {
	if squeekboard.alive() {
		return
	}
	cmd := exec.Command("squeekboard")
	cmd.Env = append(os.Environ(), "GTK_THEME=Adwaita:dark")
	squeekboard = start(cmd)
}

func gsettingsKeyboard(on bool) {
	run("gsettings", "set", "org.gnome.desktop.a11y.applications", "screen-keyboard-enabled", fmt.Sprintf("%t", on))
}

func enterTabletMode() {
	log.Println("entering tablet mode")
	inTabletMode = true
	setRot8(!rotLocked)
	ensureSqueekboard()
	gsettingsKeyboard(true)
	run("dms", "ipc", "outputs", "setProfile", "tablet")
	writeState()
}

func exitTabletMode() {
	log.Println("exiting tablet mode")
	inTabletMode = false
	setRot8(false)
	gsettingsKeyboard(false)
	run("niri", "msg", "output", display, "transform", "normal")
	run("dms", "ipc", "outputs", "setProfile", "laptop")
	writeState()
}

func toggleRotationLock() {
	if !inTabletMode {
		log.Println("rotation lock toggled outside tablet mode, ignoring")
		return
	}
	rotLocked = !rotLocked
	log.Printf("rotation %s", map[bool]string{true: "locked", false: "unlocked"}[rotLocked])
	setRot8(!rotLocked)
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

// readSwitch sends whether the tablet-mode switch is on, each time it changes.
func readSwitch(changes chan<- bool) error {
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
			changes <- ev.Value != 0
		}
	}
}

func main() {
	log.SetFlags(log.Ltime)

	if err := instance.Lock("tablet-mode"); err != nil {
		log.Fatal(err)
	}
	killExisting()
	writeState()

	sigs := make(chan os.Signal, 4)
	signal.Notify(sigs, syscall.SIGUSR1, syscall.SIGTERM, syscall.SIGINT)

	switchChanges := make(chan bool)
	go func() {
		for {
			if err := readSwitch(switchChanges); err != nil {
				log.Printf("reader: %v, restarting in 2s", err)
			}
			time.Sleep(2 * time.Second)
		}
	}()

	for {
		select {
		case on := <-switchChanges:
			if on {
				enterTabletMode()
			} else {
				exitTabletMode()
			}
		case sig := <-sigs:
			if sig != syscall.SIGUSR1 {
				rot8.stop()
				squeekboard.stop()
				return
			}
			toggleRotationLock()
		}
	}
}
