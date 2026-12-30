// Command cast-audio puts the audio of the window niri's dynamic cast shows on air, by linking it to
// the obs-audio sink OBS records instead of where it played, and takes it off air again when the
// cast moves on or stops.
//
// Whenever niri reports a cast change, it asks niri which window the dynamic cast shows now. If
// that's a different window, it links the streams it put on air back to the sinks they came from,
// then links the new window's streams to obs-audio. Casts only exist while something (OBS) captures
// one, so nothing moves otherwise. While a window is on air, its program's streams stay there:
// ones it opens later, and ones relinked to their usual sink, go back on air.
//
// It runs as a runit service: ../services/cast-audio.
package main

import (
	"bufio"
	"errors"
	"fmt"
	"log"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/ramblingenzyme/scripts/internal/niri"
)

const retryDelay = time.Second

func main() {
	log.SetFlags(0) // svlogd timestamps each line
	casts, streams := make(chan struct{}, 1), make(chan struct{}, 1)
	ended := make(chan error)
	// Either ends when niri exits at logout; runit then starts the service again, which waits for
	// the next session.
	go func() { ended <- onCastChange(casts) }()
	go func() { ended <- onStreamChange(streams) }()

	retry := time.AfterFunc(retryDelay, func() { signal(casts) })
	retry.Stop() // until something fails

	var air onAir
	for {
		var err error
		select {
		case <-casts:
			// niri won't repeat the event, so without a retry a failure would last until the next cast.
			if err = air.follow(); err != nil {
				retry.Reset(retryDelay)
			}
		case <-streams:
			err = air.keepOn()
		case err = <-ended:
			log.Fatal(err)
		}
		// Logged, not fatal: the next change should still be followed.
		if err != nil {
			log.Print(err)
		}
	}
}

// onAir is what cast-audio has put on air.
type onAir struct {
	window int64 // 0 for none
	// pid is the process whose streams go on air, including ones it opens later; 0 for none.
	pid int
	// from is where each stream on air played before, by node, to link it back there.
	from map[int]string
}

// follow puts on air the window the dynamic cast shows, if that's changed. If the graph can't be
// read, air still says what's really on air, so calling follow again picks up where it failed.
func (air *onAir) follow() error {
	window, err := niri.CastWindow()
	if err != nil || window == air.window {
		return err
	}
	g, err := readGraph()
	if err != nil {
		return err
	}
	err = air.takeOff(g)
	if window != 0 {
		err = errors.Join(err, air.putOn(window))
	}
	return err
}

func (air *onAir) takeOff(g *graph) error {
	var errs []error
	for node, sink := range air.from {
		s, ok := g.stream(node)
		if !ok {
			continue // ended while on air
		}
		// Gone, or never known: linked to nothing when it went on air.
		if _, ok := g.sinks[sink]; !ok {
			sink = g.defaultSink
		}
		if _, ok := g.sinks[sink]; !ok {
			errs = append(errs, fmt.Errorf("%s: no sink to take it off air to; left on air", s))
			continue
		}
		errs = append(errs, g.route(s, sink))
	}
	*air = onAir{}
	return errors.Join(errs...)
}

func (air *onAir) putOn(window int64) error {
	g, err := readGraph()
	if err != nil {
		return err
	}
	air.window = window // before asking: a window answered with "no audio" shouldn't be asked about again
	pid, err := windowsProcess(window, g.streams)
	if err != nil || pid == 0 {
		return err
	}
	// By process, not by stream, so a window cast before it plays goes on air once it does.
	air.pid, air.from = pid, map[int]string{}
	return air.keepOn()
}

// keepOn puts on air what the process on air plays elsewhere: every stream when it goes on air,
// then streams it opens since, and ones relinked away, as when EasyEffects restarts. Streams already
// on obs-audio, like the decks', play there by their own config and are left alone.
func (air *onAir) keepOn() error {
	if air.pid == 0 {
		return nil
	}
	g, err := readGraph()
	if err != nil {
		return err
	}
	var errs []error
	for _, s := range g.streams {
		if descendsFrom(s.PID, air.pid) && !s.playsOnlyTo(obsSink) {
			errs = append(errs, air.send(g, s))
		}
	}
	return errors.Join(errs...)
}

func (air *onAir) send(g *graph, s stream) error {
	if air.from[s.Node] == "" {
		air.from[s.Node] = s.elsewhere()
	}
	return g.route(s, obsSink)
}

// windowsProcess is the process whose audio is the window's: the window's own, found by its PID,
// except where that can't be trusted. An XWayland window, which is most games, reports
// xwayland-satellite's PID, and Proton plays from a wine process anyway; then rofi asks which
// stream is the window's, among those not on air already. 0 means none.
func windowsProcess(window int64, streams []stream) (int, error) {
	pid, err := windowPID(window)
	if err != nil || (pid != 0 && !isXWayland(pid)) {
		return pid, err
	}
	var offAir []stream
	for _, s := range streams {
		if !s.onAir() {
			offAir = append(offAir, s)
		}
	}
	picked, ok, err := ask(offAir)
	if err != nil || !ok {
		return 0, err
	}
	return picked.PID, nil
}

// ask has rofi pick which stream is the cast window's; "no audio" and Escape pick none.
func ask(streams []stream) (stream, bool, error) {
	if len(streams) == 0 {
		return stream{}, false, nil
	}
	labels := make([]string, len(streams))
	for i, s := range streams {
		labels[i] = s.String()
	}
	cmd := exec.Command("rofi", "-dmenu", "-no-custom", "-format", "i", "-p", "cast audio",
		"-mesg", "which of these is the cast window's?")
	cmd.Stdin = strings.NewReader(strings.Join(append(labels, "no audio"), "\n"))
	out, err := cmd.Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return stream{}, false, nil
	}
	if err != nil {
		return stream{}, false, fmt.Errorf("rofi: %w", err)
	}
	index, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil || index < 0 || index > len(streams) {
		return stream{}, false, fmt.Errorf("rofi: unexpected choice %q", out)
	}
	if index == len(streams) {
		return stream{}, false, nil
	}
	return streams[index], true, nil
}

// watch signals changed for each line of the command's output that match accepts, until the
// command ends.
func watch(changed chan<- struct{}, match func(line []byte) bool, name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM} // not left running if this is killed
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(nil, 16<<20) // niri's first WindowsChanged lists every window
	for scanner.Scan() {
		if match(scanner.Bytes()) {
			signal(changed)
		}
	}
	return errors.Join(fmt.Errorf("%s's event stream ended", name), scanner.Err(), cmd.Wait())
}

// signal wakes the main loop without blocking: one pending wakeup covers any number of changes,
// since each one rereads the whole state.
func signal(ch chan<- struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}
