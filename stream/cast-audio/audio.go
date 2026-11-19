package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os/exec"
	"slices"
	"strconv"
	"strings"
)

// obsSink is the null sink OBS records, defined by the dotfiles' pipewire config.
const obsSink = "obs-audio"

// A stream is a program's audio output.
type stream struct {
	Node, PID  int
	App, Media string
	Sinks      []string // node names of the sinks it's linked to
}

func (s stream) String() string { return s.App + " · " + s.Media }

func (s stream) onAir() bool { return slices.Contains(s.Sinks, obsSink) }

func (s stream) playsOnlyTo(sink string) bool { return len(s.Sinks) == 1 && s.Sinks[0] == sink }

// elsewhere is a sink other than obsSink the stream plays to, or "".
func (s stream) elsewhere() string {
	for _, sink := range s.Sinks {
		if sink != obsSink {
			return sink
		}
	}
	return ""
}

// graph is PipeWire's audio graph as pw-dump reports it: just what routing streams to sinks needs.
type graph struct {
	streams     []stream
	sinks       map[string]int // node name → node ID
	sinkNames   map[int]string // node ID → node name
	ports       map[int][]port // node ID → its ports
	links       []link
	defaultSink string
}

type port struct {
	ID      int
	Output  bool
	Channel string
}

type link struct{ OutPort, InPort, InNode int }

func readGraph() (*graph, error) {
	out, err := exec.Command("pw-dump").Output()
	if err != nil {
		return nil, fmt.Errorf("pw-dump: %w", err)
	}
	var objects []struct {
		ID   int    `json:"id"`
		Type string `json:"type"`
		Info *struct {
			Direction  string         `json:"direction"`
			Props      map[string]any `json:"props"`
			OutputPort int            `json:"output-port-id"`
			InputPort  int            `json:"input-port-id"`
			InputNode  int            `json:"input-node-id"`
		} `json:"info"`
		Props    map[string]any `json:"props"`
		Metadata []struct {
			Key   string `json:"key"`
			Value any    `json:"value"`
		} `json:"metadata"`
	}
	if err := json.Unmarshal(out, &objects); err != nil {
		return nil, fmt.Errorf("pw-dump: %w", err)
	}

	g := &graph{sinks: map[string]int{}, sinkNames: map[int]string{}, ports: map[int][]port{}}
	for _, o := range objects {
		switch {
		case o.Type == "PipeWire:Interface:Metadata" && prop(o.Props, "metadata.name") == "default":
			for _, m := range o.Metadata {
				if v, ok := m.Value.(map[string]any); ok && m.Key == "default.audio.sink" {
					g.defaultSink = prop(v, "name")
				}
			}
		case o.Info == nil: // objects being torn down are listed without info
		case o.Type == "PipeWire:Interface:Node":
			switch prop(o.Info.Props, "media.class") {
			case "Audio/Sink":
				name := prop(o.Info.Props, "node.name")
				g.sinks[name], g.sinkNames[o.ID] = o.ID, name
			case "Stream/Output/Audio":
				pid, _ := strconv.Atoi(prop(o.Info.Props, "application.process.id"))
				g.streams = append(g.streams, stream{Node: o.ID, PID: pid,
					App: prop(o.Info.Props, "application.name"), Media: prop(o.Info.Props, "media.name")})
			}
		case o.Type == "PipeWire:Interface:Port":
			node, _ := strconv.Atoi(prop(o.Info.Props, "node.id"))
			g.ports[node] = append(g.ports[node], port{o.ID, o.Info.Direction == "output", prop(o.Info.Props, "audio.channel")})
		case o.Type == "PipeWire:Interface:Link":
			g.links = append(g.links, link{o.Info.OutputPort, o.Info.InputPort, o.Info.InputNode})
		}
	}
	if _, ok := g.sinks[obsSink]; !ok {
		return nil, fmt.Errorf("no %s sink; OBS has nothing to record audio from", obsSink)
	}
	for i, s := range g.streams {
		for _, l := range g.linksFrom(s.Node) {
			if name, ok := g.sinkNames[l.InNode]; ok && !slices.Contains(g.streams[i].Sinks, name) {
				g.streams[i].Sinks = append(g.streams[i].Sinks, name)
			}
		}
	}
	return g, nil
}

// prop reads a pw-dump property as a string; IDs and PIDs come as numbers.
func prop(props map[string]any, key string) string {
	switch v := props[key].(type) {
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	return ""
}

func (g *graph) stream(node int) (stream, bool) {
	for _, s := range g.streams {
		if s.Node == node {
			return s, true
		}
	}
	return stream{}, false
}

func (g *graph) linksFrom(node int) []link {
	var out []link
	for _, p := range g.ports[node] {
		for _, l := range g.links {
			if p.Output && l.OutPort == p.ID {
				out = append(out, l)
			}
		}
	}
	return out
}

// route links the stream to the sink and only to it, among sinks: links to anything else, like
// OBS capturing the program directly, are left alone. It links before unlinking, so the stream
// never drops out.
//
// Moving the stream (pactl move-sink-input) would be one call, but it changes the stream's target,
// which EasyEffects watches and puts back. Links leave the target alone.
func (g *graph) route(s stream, sink string) error {
	want := g.pairs(s.Node, g.sinks[sink])
	var errs []error
	for _, l := range want {
		if !slices.ContainsFunc(g.links, func(have link) bool { return have.OutPort == l.OutPort && have.InPort == l.InPort }) {
			errs = append(errs, pwLink(strconv.Itoa(l.OutPort), strconv.Itoa(l.InPort)))
		}
	}
	for _, l := range g.linksFrom(s.Node) {
		if _, toSink := g.sinkNames[l.InNode]; toSink && l.InNode != g.sinks[sink] {
			errs = append(errs, pwLink("-d", strconv.Itoa(l.OutPort), strconv.Itoa(l.InPort)))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}
	log.Printf("%s → %s", s, sink)
	return nil
}

// pairs matches the stream's output ports to the sink's input ports by channel. A mono stream
// feeds every channel; channels the sink lacks (5.1 into stereo) fall back to position.
func (g *graph) pairs(streamNode, sinkNode int) []link {
	var outs, ins []port
	for _, p := range g.ports[streamNode] {
		if p.Output {
			outs = append(outs, p)
		}
	}
	for _, p := range g.ports[sinkNode] {
		if !p.Output {
			ins = append(ins, p)
		}
	}
	if len(ins) == 0 {
		return nil
	}
	var pairs []link
	for i, o := range outs {
		if o.Channel == "MONO" {
			for _, in := range ins {
				pairs = append(pairs, link{o.ID, in.ID, sinkNode})
			}
			continue
		}
		in := ins[i%len(ins)]
		if j := slices.IndexFunc(ins, func(in port) bool { return in.Channel == o.Channel }); j >= 0 {
			in = ins[j]
		}
		pairs = append(pairs, link{o.ID, in.ID, sinkNode})
	}
	return pairs
}

func pwLink(args ...string) error {
	if out, err := exec.Command("pw-link", args...).CombinedOutput(); err != nil {
		return fmt.Errorf("pw-link %s: %w: %s", strings.Join(args, " "), err, out)
	}
	return nil
}

// onStreamChange signals changed for each stream that appears or changes, until pactl's event
// stream ends. Streams on air get relinked away: WirePlumber or EasyEffects reassert their usual
// sink, as on a track change or when EasyEffects restarts, and programs open new ones.
func onStreamChange(changed chan<- struct{}) error {
	isStream := func(line []byte) bool { // Event 'new' on sink-input #2460
		return bytes.Contains(line, []byte(" on sink-input ")) && !bytes.Contains(line, []byte("'remove'"))
	}
	return watch(changed, isStream, "pactl", "subscribe")
}
