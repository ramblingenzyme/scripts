// Package rofi asks the user to choose from a list, through rofi's dmenu mode.
package rofi

import (
	"context"
	"errors"
	"fmt"
	"html"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
)

var ErrCancelled = errors.New("cancelled")

// Pick shows labels under message and returns the index of the one chosen, or ErrCancelled on Escape.
func Pick(ctx context.Context, prompt, message string, labels []string) (int, error) {
	// -mesg takes Pango markup, and URLs carry & that would break it.
	cmd := exec.CommandContext(ctx, "rofi", "-dmenu", "-no-custom", "-format", "i", "-p", prompt,
		"-mesg", html.EscapeString(message))
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM} // no picker left open by a killed caller
	cmd.Stdin = strings.NewReader(strings.Join(labels, "\n"))
	out, err := cmd.Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return 0, ErrCancelled
	}
	if err != nil {
		return 0, fmt.Errorf("rofi: %w", err)
	}
	index, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil || index < 0 || index >= len(labels) {
		return 0, fmt.Errorf("rofi: unexpected choice %q", out)
	}
	return index, nil
}
