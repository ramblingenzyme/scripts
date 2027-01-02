package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"path/filepath"
)

func socketPath(deck string) string {
	return filepath.Join(runtimeDir, "mpv-deck-"+deck+".sock")
}

// ipc runs one command on a deck's mpv and returns its data: nil when the property is
// unavailable, e.g. time-pos with nothing loaded.
func ipc(deck string, command ...any) (json.RawMessage, error) {
	conn, err := net.Dial("unix", socketPath(deck))
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	if err := json.NewEncoder(conn).Encode(map[string]any{"command": command, "request_id": 1}); err != nil {
		return nil, err
	}
	// mpv broadcasts events on every connection, so skip messages until our reply.
	replies := json.NewDecoder(conn)
	for {
		var reply struct {
			RequestID *int            `json:"request_id"`
			Error     string          `json:"error"`
			Data      json.RawMessage `json:"data"`
		}
		if err := replies.Decode(&reply); err != nil {
			if errors.Is(err, io.EOF) {
				return nil, fmt.Errorf("deck %s closed before replying", deck)
			}
			return nil, err
		}
		if reply.RequestID == nil || *reply.RequestID != 1 {
			continue
		}
		switch reply.Error {
		case "success":
			return reply.Data, nil
		case "property unavailable":
			return nil, nil
		}
		return nil, fmt.Errorf("deck %s: %v: %s", deck, command, reply.Error)
	}
}

// get reads a property, leaving T's zero value when it's unavailable.
func get[T any](deck, property string) (T, error) {
	var value T
	data, err := ipc(deck, "get_property", property)
	if err != nil || data == nil {
		return value, err
	}
	if err := json.Unmarshal(data, &value); err != nil {
		return value, fmt.Errorf("deck %s: %s: %w", deck, property, err)
	}
	return value, nil
}

// do runs a command whose reply carries nothing.
func do(deck string, command ...any) error {
	_, err := ipc(deck, command...)
	return err
}

func set(deck, property string, value any) error {
	return do(deck, "set_property", property, value)
}

func isRunning(deck string) bool {
	// Any failure counts: a deck mid-shutdown still accepts connections, then drops them.
	return do(deck, "get_property", "pid") == nil
}

// seek moves the deck to a time in its video, and returns once it shows the frame there.
func seek(ctx context.Context, deck string, seconds float64, mode string) error {
	conn, err := net.Dial("unix", socketPath(deck))
	if err != nil {
		return err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()

	command := map[string]any{"command": []any{"seek", seconds, mode}, "request_id": 1}
	if err := json.NewEncoder(conn).Encode(command); err != nil {
		return err
	}
	messages := json.NewDecoder(conn)
	for accepted := false; ; {
		var message struct {
			RequestID int    `json:"request_id"`
			Error     string `json:"error"`
			Event     string `json:"event"`
		}
		if err := messages.Decode(&message); err != nil {
			return cmp.Or(ctx.Err(), err)
		}
		switch {
		case message.RequestID == 1 && message.Error != "success":
			return fmt.Errorf("deck %s: seek: %s", deck, message.Error)
		case message.RequestID == 1:
			accepted = true
		case accepted && message.Event == "playback-restart": // one before the reply is from an earlier seek
			return nil
		}
	}
}

// waitForEOF blocks until the deck's current video ends. It reports false if the deck closes
// first, and returns ctx's error if ctx is cancelled first.
func waitForEOF(ctx context.Context, deck string) (bool, error) {
	conn, err := net.Dial("unix", socketPath(deck))
	if err != nil {
		return false, err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()

	if err := json.NewEncoder(conn).Encode(map[string]any{"command": []any{"observe_property", 1, "eof-reached"}}); err != nil {
		return false, err
	}
	events := json.NewDecoder(conn)
	for {
		var event struct {
			Event string          `json:"event"`
			Name  string          `json:"name"`
			Data  json.RawMessage `json:"data"`
		}
		if err := events.Decode(&event); err != nil {
			if ctx.Err() != nil {
				return false, ctx.Err()
			}
			return false, nil
		}
		if event.Event == "property-change" && event.Name == "eof-reached" && string(event.Data) == "true" {
			return true, nil
		}
	}
}
