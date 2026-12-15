package main

import (
	"context"
	"os/exec"
	"sync"
)

// Background processes own their process group/job, rather than relying on
// CommandContext killing only the direct child. No shell is used for MCP argv.
func startManaged(ctx context.Context, cmd *exec.Cmd) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	prepareManaged(cmd)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	kill, err := attachManaged(cmd)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, err
	}
	done := make(chan struct{})
	var once sync.Once
	cleanup := func() { once.Do(func() { close(done); kill() }) }
	go func() {
		select {
		case <-ctx.Done():
			cleanup()
		case <-done:
		}
	}()
	return cleanup, nil
}
