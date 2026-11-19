// Package niri asks the running niri compositor about its windows and casts, and acts on them,
// through niri msg.
package niri

import (
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
)

type Window struct {
	ID          int64 `json:"id"`
	PID         int   `json:"pid"` // 0 when niri doesn't know it
	WorkspaceID int64 `json:"workspace_id"`
}

func Windows() ([]Window, error) {
	var windows []Window
	return windows, JSON("windows", &windows)
}

// FocusedWindow is nil when nothing has focus.
func FocusedWindow() (*Window, error) {
	var w *Window
	err := JSON("focused-window", &w)
	return w, err
}

// CastWindow is the window the dynamic cast shows: 0 if it shows an output or nothing, or nothing
// captures a cast, since niri only lists casts while something (OBS) captures one.
func CastWindow() (int64, error) {
	var casts []struct {
		IsDynamicTarget bool            `json:"is_dynamic_target"`
		Target          json.RawMessage `json:"target"`
	}
	if err := JSON("casts", &casts); err != nil {
		return 0, err
	}
	for _, c := range casts {
		// Decoded alone, since other targets (an output, or nothing) can be bare strings, which
		// would fail decoding the whole list.
		var target struct {
			Window *struct {
				ID int64 `json:"id"`
			} `json:"Window"`
		}
		if c.IsDynamicTarget && json.Unmarshal(c.Target, &target) == nil && target.Window != nil {
			return target.Window.ID, nil
		}
	}
	return 0, nil
}

// JSON decodes niri's answer to request (windows, workspaces, casts…) into into.
func JSON(request string, into any) error {
	out, err := msg("--json", request)
	if err != nil {
		return err
	}
	return json.Unmarshal(out, into)
}

func Action(args ...string) error {
	_, err := msg(append([]string{"action"}, args...)...)
	return err
}

func msg(args ...string) ([]byte, error) {
	out, err := exec.Command("niri", append([]string{"msg"}, args...)...).Output()
	if err != nil {
		return nil, fmt.Errorf("niri msg %s: %w", strings.Join(args, " "), err)
	}
	return out, nil
}
