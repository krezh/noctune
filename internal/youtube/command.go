package youtube

import (
	"context"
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
