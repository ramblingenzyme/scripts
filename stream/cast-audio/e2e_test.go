package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The niri fake streams events from the $NIRI_EVENTS FIFO, which the test writes, and lists
// $NIRI_CASTS and $NIRI_WINDOWS as the casts and windows.
const fakeNiri = `#!/bin/sh
case "$*" in
*event-stream*) exec cat "$NIRI_EVENTS" ;;
*casts*) cat "$NIRI_CASTS" 2>/dev/null || echo '[]' ;;
*windows*) cat "$NIRI_WINDOWS" ;;
esac
`

// The pw-dump fake prints the graph in $PW_GRAPH, or fails and leaves $PW_GRAPH.missed when it isn't
// there. The pw-link fake edits the graph for real, and logs every call. pactl only streams events, from the $PACTL_EVENTS FIFO.
const fakePWDump = `#!/bin/sh
cat "$PW_GRAPH" || { touch "$PW_GRAPH.missed"; exit 1; }
`

const fakePWLink = `#!/bin/sh
echo "$*" >> "$PW_LOG"
if [ "$1" = -d ]; then
  o=$2 i=$3
  filter='map(select(.type != "PipeWire:Interface:Link" or .info["output-port-id"] != $o or .info["input-port-id"] != $i))'
else
  o=$1 i=$2
  filter='(map(select(.id == $i))[0].info.props["node.id"]) as $n
    | . + [{"id": (10000 + length), "type": "PipeWire:Interface:Link",
            "info": {"output-port-id": $o, "input-port-id": $i, "input-node-id": $n}}]'
fi
jq --argjson o "$o" --argjson i "$i" "$filter" "$PW_GRAPH" > "$PW_GRAPH.new" && mv "$PW_GRAPH.new" "$PW_GRAPH"
`

const fakePactl = `#!/bin/sh
exec cat "$PACTL_EVENTS"
`

// The rofi fake logs the labels it was shown and answers with $ROFI_PICK, an index.
const fakeRofi = `#!/bin/sh
cat > "$ROFI_LOG"
echo "$ROFI_PICK"
`

const (
	obs      = 33
	speakers = 65
)

// One session: a browser window cast, which opens another stream while on air, then a deck, then
// an XWayland game, then OBS stops.
func TestAudioFollowsTheCast(t *testing.T) {
	scratch := t.TempDir()
	fakes := filepath.Join(scratch, "bin")
	if err := os.Mkdir(fakes, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"niri": fakeNiri, "pw-dump": fakePWDump, "pw-link": fakePWLink,
		"pactl": fakePactl, "rofi": fakeRofi} {
		if err := os.WriteFile(filepath.Join(fakes, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// A process named like xwayland-satellite, whose PID an XWayland game's window reports.
	sleep, err := os.ReadFile("/usr/bin/sleep")
	if err != nil {
		t.Fatal(err)
	}
	satellitePath := filepath.Join(scratch, "xwayland-satellite")
	if err := os.WriteFile(satellitePath, sleep, 0o755); err != nil {
		t.Fatal(err)
	}
	satellite := exec.Command(satellitePath, "60")
	if err := satellite.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { satellite.Process.Kill(); satellite.Wait() })

	// A browser on Chromium's engine, which plays audio from a child process, not the window's.
	chromium := exec.Command("sh", "-c", "sleep 60 & wait")
	if err := chromium.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { chromium.Process.Kill(); chromium.Wait() })
	audioService := childOf(t, chromium.Process.Pid)
	t.Cleanup(func() { syscall.Kill(audioService, syscall.SIGKILL) })

	const firefox, music, deck = 4242, 1111, 7777
	writeJSON(t, filepath.Join(scratch, "windows"), []map[string]any{
		{"id": 9, "pid": firefox},
		{"id": 1, "pid": deck},
		{"id": 12, "pid": satellite.Process.Pid},
		{"id": 20, "pid": chromium.Process.Pid},
	})
	pwGraph := filepath.Join(scratch, "graph")
	g := &fakeGraph{}
	g.sink(obs, "obs-audio")
	g.sink(speakers, "speakers")
	g.stream(5, firefox, "Firefox", "video", speakers)
	g.stream(6, music, "Music", "song", speakers)
	g.stream(8, deck, "mpv", "deck a", obs) // the decks' profile plays into obs-audio
	g.stream(11, audioService, "qutebrowser", "Playback", speakers)
	writeJSON(t, pwGraph, g.objects)

	niriEvents, pactlEvents := filepath.Join(scratch, "niri-events"), filepath.Join(scratch, "pactl-events")
	for _, fifo := range []string{niriEvents, pactlEvents} {
		if err := syscall.Mkfifo(fifo, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	pwLog, rofiLog := filepath.Join(scratch, "pw-link.log"), filepath.Join(scratch, "rofi.log")
	casts := filepath.Join(scratch, "casts")

	binary := filepath.Join(scratch, "cast-audio")
	if out, err := exec.Command("go", "build", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("building: %v\n%s", err, out)
	}
	watcher := exec.Command(binary)
	watcher.Env = append(os.Environ(), "PATH="+fakes+":"+os.Getenv("PATH"),
		"NIRI_EVENTS="+niriEvents, "NIRI_WINDOWS="+filepath.Join(scratch, "windows"), "NIRI_CASTS="+casts,
		"PW_GRAPH="+pwGraph, "PW_LOG="+pwLog, "PACTL_EVENTS="+pactlEvents,
		"ROFI_LOG="+rofiLog, "ROFI_PICK=1")
	var output strings.Builder
	watcher.Stdout, watcher.Stderr = &output, &output
	if err := watcher.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { watcher.Process.Kill(); watcher.Wait(); t.Log(output.String()) })
	niri, pactl := openFIFO(t, niriEvents), openFIFO(t, pactlEvents)
	send := func(to *os.File, event string) {
		t.Helper()
		if _, err := fmt.Fprintln(to, event); err != nil {
			t.Fatal(err)
		}
	}
	// castTo makes the dynamic cast show the window, as niri reports it from then on, and sends
	// the event announcing it.
	castTo := func(window int) {
		t.Helper()
		writeJSON(t, casts, []map[string]any{{"stream_id": 1, "is_dynamic_target": true,
			"target": map[string]any{"Window": map[string]any{"id": window}}}})
		send(niri, `{"CastStartedOrChanged":{"cast":{"stream_id":1}}}`)
	}
	playsTo := func(node int) string { return sinksOf(readFakeGraph(t, pwGraph), node) }
	waitFor := func(what string, done func() bool) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); !done(); time.Sleep(20 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting until %s; pw-link calls:\n%s", what, read(pwLog))
			}
		}
	}
	on := func(nodes ...int) func() bool {
		return func() bool { return !slices.ContainsFunc(nodes, func(n int) bool { return playsTo(n) != "obs-audio" }) }
	}
	off := func(nodes ...int) func() bool {
		return func() bool { return !slices.ContainsFunc(nodes, func(n int) bool { return playsTo(n) != "speakers" }) }
	}

	// whilePWDumpFails does what's given with the graph unreadable until cast-audio has tried to read it.
	whilePWDumpFails := func(do func()) {
		t.Helper()
		away := pwGraph + ".away"
		if err := os.Rename(pwGraph, away); err != nil {
			t.Fatal(err)
		}
		do()
		waitFor("pw-dump has failed", func() bool { return os.Remove(pwGraph+".missed") == nil })
		if err := os.Rename(away, pwGraph); err != nil {
			t.Fatal(err)
		}
	}

	// The full state up front, as the real stream sends it; nothing is cast yet.
	send(niri, `{"WorkspacesChanged":{"workspaces":[]}}`)
	send(niri, `{"CastsChanged":{"casts":[]}}`)

	whilePWDumpFails(func() { castTo(9) })
	waitFor("the browser's audio is on air", on(5))
	if playsTo(6) != "speakers" {
		t.Error("another program's audio went on air")
	}

	// A new track: WirePlumber links the new stream where the program usually plays.
	g.objects = readFakeGraph(t, pwGraph)
	g.stream(10, firefox, "Firefox", "track 2", speakers)
	writeJSON(t, pwGraph, g.objects)
	send(pactl, "Event 'new' on sink-input #10")
	waitFor("the browser's new stream is on air", on(10))

	castTo(20)
	waitFor("the Chromium-engine browser's audio is on air", on(11))
	waitFor("the first browser's audio is off air", off(5, 10))

	castTo(1)
	waitFor("the browsers' audio is off air", off(5, 10, 11))
	if strings.Contains(read(pwLog), "81 ") || strings.Contains(read(pwLog), "82 ") {
		t.Error("the deck's stream was relinked; it's on obs-audio already")
	}

	castTo(12)
	waitFor("the picked stream is on air", on(6))
	if shown := read(rofiLog); shown != "Firefox · video\nMusic · song\nqutebrowser · Playback\nFirefox · track 2\nno audio" {
		t.Errorf("rofi was shown %q", shown)
	}

	whilePWDumpFails(func() {
		writeJSON(t, casts, []any{})
		send(niri, `{"CastStopped":{"stream_id":1}}`)
	})
	waitFor("the game's audio is off air once OBS stops", off(6))
	if playsTo(8) != "obs-audio" {
		t.Error("the deck's stream left obs-audio")
	}
}

// childOf waits for the process's first child to start.
func childOf(t *testing.T, pid int) int {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		children, _ := os.ReadFile(fmt.Sprintf("/proc/%d/task/%d/children", pid, pid))
		if fields := strings.Fields(string(children)); len(fields) > 0 {
			child, _ := strconv.Atoi(fields[0])
			return child
		}
	}
	t.Fatalf("process %d started no child", pid)
	return 0
}

// openFIFO blocks until the fake reading it has started.
func openFIFO(t *testing.T, path string) *os.File {
	t.Helper()
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

// fakeGraph builds pw-dump's output: nodes, each with FL and FR ports numbered node*10+1 and +2,
// and the links between them.
type fakeGraph struct{ objects []fakeObject }

type fakeObject struct {
	ID   int    `json:"id"`
	Type string `json:"type"`
	Info struct {
		Direction  string         `json:"direction,omitempty"`
		Props      map[string]any `json:"props,omitempty"`
		OutputPort int            `json:"output-port-id,omitempty"`
		InputPort  int            `json:"input-port-id,omitempty"`
		InputNode  int            `json:"input-node-id,omitempty"`
	} `json:"info"`
}

func (g *fakeGraph) node(id int, props map[string]any, direction string) {
	n := fakeObject{ID: id, Type: "PipeWire:Interface:Node"}
	n.Info.Props = props
	g.objects = append(g.objects, n)
	for i, channel := range []string{"FL", "FR"} {
		p := fakeObject{ID: id*10 + 1 + i, Type: "PipeWire:Interface:Port"}
		p.Info.Direction = direction
		p.Info.Props = map[string]any{"node.id": id, "audio.channel": channel}
		g.objects = append(g.objects, p)
	}
}

func (g *fakeGraph) sink(id int, name string) {
	g.node(id, map[string]any{"media.class": "Audio/Sink", "node.name": name}, "input")
}

func (g *fakeGraph) stream(id, pid int, app, media string, sink int) {
	g.node(id, map[string]any{"media.class": "Stream/Output/Audio", "application.process.id": pid,
		"application.name": app, "media.name": media}, "output")
	for i := range 2 {
		l := fakeObject{ID: 1000 + len(g.objects), Type: "PipeWire:Interface:Link"}
		l.Info.OutputPort, l.Info.InputPort, l.Info.InputNode = id*10+1+i, sink*10+1+i, sink
		g.objects = append(g.objects, l)
	}
}

func readFakeGraph(t *testing.T, path string) []fakeObject {
	t.Helper()
	var objects []fakeObject
	data, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(data, &objects)
	}
	if err != nil {
		t.Fatal(err)
	}
	return objects
}

// sinksOf names the sinks the node's FL port links to, sorted and joined by commas.
func sinksOf(objects []fakeObject, node int) string {
	names := map[int]string{}
	for _, o := range objects {
		if o.Type == "PipeWire:Interface:Node" {
			names[o.ID], _ = o.Info.Props["node.name"].(string)
		}
	}
	var sinks []string
	for _, o := range objects {
		if o.Type == "PipeWire:Interface:Link" && o.Info.OutputPort == node*10+1 {
			sinks = append(sinks, names[o.Info.InputNode])
		}
	}
	slices.Sort(sinks)
	return strings.Join(sinks, ",")
}

func writeJSON(t *testing.T, path string, v any) {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(path string) string {
	data, _ := os.ReadFile(path)
	return string(data)
}
