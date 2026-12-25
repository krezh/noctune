package youtube

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"syscall"
	"time"
)

// killWaitDelay is how long Wait allows for output pipes to close once a
// canceled yt-dlp has been killed.
const killWaitDelay = 2 * time.Second

// command builds a yt-dlp invocation whose cancellation also kills the
// helpers yt-dlp starts, such as the ffmpeg it hands livestreams to. They
// share its output pipe and would otherwise keep running and writing.
func (c *Client) command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, c.ytDlpPath, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = killWaitDelay
	return cmd
}

// output runs yt-dlp to completion within timeout and returns what it
// printed. what describes the call in errors.
func (c *Client) output(ctx context.Context, timeout time.Duration, what string, args ...string) (string, error) {
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	release, err := c.acquireProcess(runCtx)
	if err != nil {
		return "", err
	}
	defer release()

	cmd := c.command(runCtx, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", commandError(ctx, what, err, stderr.String())
	}
	return stdout.String(), nil
}

// commandError describes a failed yt-dlp run. A killed process only reports
// "signal: killed", so if the caller gave up, that is returned instead, for
// errors.Is to recognize. Age-restricted videos match ErrAgeRestricted.
func commandError(caller context.Context, what string, err error, stderr string) error {
	if caller.Err() != nil {
		return fmt.Errorf("yt-dlp %s: %w", what, caller.Err())
	}
	if stderr == "" {
		return fmt.Errorf("yt-dlp %s: %w", what, err)
	}
	if isAgeRestricted(stderr) {
		return fmt.Errorf("yt-dlp %s: %w: %w: %s", what, ErrAgeRestricted, err, stderr)
	}
	return fmt.Errorf("yt-dlp %s: %w: %s", what, err, stderr)
}
