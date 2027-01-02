package main

import (
	"context"
	_ "embed"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

//go:embed mediamtx.yml
var mediamtxConfig []byte

// startViewer runs MediaMTX until ctx is cancelled, so OBS's recording output can be watched from a
// browser. Its failures are only notified: plumbed videos don't depend on it.
func startViewer(ctx context.Context) {
	failed := func(err error) { notify("decks: MediaMTX failed, so OBS can't record to the viewer", err.Error()) }
	config := filepath.Join(runtimeDir, "mediamtx.yml")
	if err := os.WriteFile(config, mediamtxConfig, 0o600); err != nil {
		failed(err)
		return
	}
	log, err := os.Create(filepath.Join(runtimeDir, "mediamtx.log"))
	if err != nil {
		failed(err)
		return
	}
	defer log.Close()
	viewer := exec.CommandContext(ctx, "mediamtx", config)
	viewer.Stdout, viewer.Stderr = log, log
	// Goes with the listener however it dies, or the next one would find the ports taken.
	viewer.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM}
	if err := viewer.Start(); err != nil {
		failed(err)
		return
	}
	go func() {
		viewer.Wait()
		if ctx.Err() == nil {
			failed(errors.New(viewer.ProcessState.String() + "; see " + log.Name()))
		}
	}()
}
