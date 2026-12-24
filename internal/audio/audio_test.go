package audio

import (
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestStopIsConcurrentSafe(t *testing.T) {
	h := &Handle{stopCh: make(chan struct{}), doneCh: make(chan error, 1), cleanupDone: make(chan struct{})}

	var wg sync.WaitGroup
	for range 100 {
		wg.Go(h.Stop)
	}
	wg.Wait()

	select {
	case <-h.stopCh:
	default:
		t.Fatal("Stop did not close stopCh")
	}
	select {
	case err := <-h.Done():
		t.Fatalf("Done fired before cleanup completed: %v", err)
	default:
	}
	close(h.cleanupDone)
	if err := <-h.Done(); err != nil {
		t.Fatalf("Done() error = %v, want nil", err)
	}
}

func TestPlayReportsFFmpegFailure(t *testing.T) {
	dir := t.TempDir()
	ffmpeg := filepath.Join(dir, "ffmpeg")
	if err := os.WriteFile(ffmpeg, []byte("#!/bin/sh\necho encoder failed >&2\nexit 42\n"), 0o755); err != nil {
		t.Fatalf("write fake ffmpeg: %v", err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	h, err := Play(io.NopCloser(strings.NewReader("audio")), Options{Volume: 100})
	if err != nil {
		t.Fatalf("Play() error = %v", err)
	}
	if _, err := h.ProvideOpusFrame(); err == nil || !strings.Contains(err.Error(), "encoder failed") {
		t.Fatalf("ProvideOpusFrame() error = %v, want ffmpeg failure", err)
	}
	if _, err := h.ProvideOpusFrame(); err != io.EOF {
		t.Fatalf("second ProvideOpusFrame() error = %v, want EOF after the failure was reported once", err)
	}
	if err := <-h.Done(); err == nil || !strings.Contains(err.Error(), "encoder failed") {
		t.Fatalf("Done() error = %v, want ffmpeg failure", err)
	}
}
func TestPlayPreservesZeroVolumeAndConfiguredFFmpeg(t *testing.T) {
	dir := t.TempDir()
	capture := filepath.Join(dir, "args")
	ffmpeg := filepath.Join(dir, "custom-ffmpeg")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$CAPTURE\"\nexit 42\n"
	if err := os.WriteFile(ffmpeg, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake ffmpeg: %v", err)
	}
	t.Setenv("CAPTURE", capture)
	t.Setenv("PATH", dir)

	h, err := Play(io.NopCloser(strings.NewReader("audio")), Options{Volume: 0, FFmpegPath: ffmpeg})
	if err != nil {
		t.Fatalf("Play() error = %v", err)
	}
	_, _ = h.ProvideOpusFrame()
	args, err := os.ReadFile(capture)
	if err != nil {
		t.Fatalf("read captured arguments: %v", err)
	}
	if !strings.Contains(string(args), "volume=volume=0.000000") {
		t.Fatalf("ffmpeg arguments did not preserve mute: %s", args)
	}
}

func TestPlayLoudnessNormalization(t *testing.T) {
	for _, tc := range []struct {
		name      string
		opts      Options
		wantChain string
		wantBurst string
	}{
		{
			name:      "enabled",
			opts:      Options{Volume: 50, Normalize: true, LoudnessTarget: -14},
			wantChain: ",loudnorm=I=-14:TP=-1.5:LRA=20,volume=volume=0.500000:eval=frame",
			wantBurst: "5",
		},
		{
			name:      "disabled",
			opts:      Options{Volume: 50, LoudnessTarget: -14},
			wantChain: ",volume=volume=0.500000:eval=frame",
			wantBurst: "2",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			capture := filepath.Join(dir, "args")
			ffmpeg := filepath.Join(dir, "custom-ffmpeg")
			script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$CAPTURE\"\nexit 42\n"
			if err := os.WriteFile(ffmpeg, []byte(script), 0o755); err != nil {
				t.Fatalf("write fake ffmpeg: %v", err)
			}
			t.Setenv("CAPTURE", capture)
			tc.opts.FFmpegPath = ffmpeg

			h, err := Play(io.NopCloser(strings.NewReader("audio")), tc.opts)
			if err != nil {
				t.Fatalf("Play() error = %v", err)
			}
			_, _ = h.ProvideOpusFrame()
			raw, err := os.ReadFile(capture)
			if err != nil {
				t.Fatalf("read captured arguments: %v", err)
			}
			args := strings.Split(strings.TrimSpace(string(raw)), "\n")
			var chain, burst string
			for i, arg := range args[:len(args)-1] {
				switch arg {
				case "-af":
					chain = args[i+1]
				case "-readrate_initial_burst":
					burst = args[i+1]
				}
			}
			if !strings.HasSuffix(chain, tc.wantChain) {
				t.Fatalf("filter chain = %q, want suffix %q", chain, tc.wantChain)
			}
			if burst != tc.wantBurst {
				t.Fatalf("-readrate_initial_burst = %q, want %q", burst, tc.wantBurst)
			}
		})
	}
}

func TestDoneWaitsForBufferedFrames(t *testing.T) {
	h := &Handle{
		stopCh: make(chan struct{}),
		doneCh: make(chan error, 1),
		frames: make(chan []byte, 2),
	}
	h.frames <- []byte("first")
	h.frames <- []byte("second")
	close(h.frames)

	for range 2 {
		if _, err := h.ProvideOpusFrame(); err != nil {
			t.Fatalf("provide buffered frame: %v", err)
		}
		select {
		case err := <-h.Done():
			t.Fatalf("Done fired before buffered frames were consumed: %v", err)
		default:
		}
	}

	if _, err := h.ProvideOpusFrame(); err != io.EOF {
		t.Fatalf("ProvideOpusFrame() error = %v, want EOF", err)
	}
	if err := <-h.Done(); err != nil {
		t.Fatalf("Done() error = %v, want nil", err)
	}
}

func TestCloseReportsProviderClosed(t *testing.T) {
	h := &Handle{stopCh: make(chan struct{}), doneCh: make(chan error, 1), cleanupDone: make(chan struct{})}
	h.Close()
	close(h.cleanupDone)
	if err := <-h.Done(); !errors.Is(err, ErrProviderClosed) {
		t.Fatalf("Done() error = %v, want ErrProviderClosed", err)
	}
}

func TestCloseAfterStopKeepsStopResult(t *testing.T) {
	h := &Handle{stopCh: make(chan struct{}), doneCh: make(chan error, 1), cleanupDone: make(chan struct{})}
	h.Stop()
	h.Close()
	close(h.cleanupDone)
	if err := <-h.Done(); err != nil {
		t.Fatalf("Done() error = %v, want nil", err)
	}
}

// TestPlayRealFFmpeg catches ffmpeg releases that reject or change the options
// Play uses. It skips without a suitable ffmpeg unless REQUIRE_FFMPEG is set.
func TestPlayRealFFmpeg(t *testing.T) {
	unavailable := t.Skipf
	if os.Getenv("REQUIRE_FFMPEG") != "" {
		unavailable = t.Fatalf
	}
	filters, err := exec.Command("ffmpeg", "-hide_banner", "-filters").Output()
	if err != nil {
		unavailable("run ffmpeg: %v", err)
	}
	if !strings.Contains(string(filters), " azmq ") {
		unavailable("ffmpeg was built without the azmq filter")
	}

	const clipLength = 4 * time.Second
	clip := filepath.Join(t.TempDir(), "clip.webm")
	out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "sine=d=4", "-c:a", "libopus", clip).CombinedOutput()
	if err != nil {
		t.Fatalf("generate clip: %v: %s", err, out)
	}

	for _, tc := range []struct {
		name string
		opts Options
	}{
		{name: "plain", opts: Options{Volume: 50}},
		{name: "normalized", opts: Options{Volume: 50, Normalize: true, LoudnessTarget: -14}},
		{name: "start offset", opts: Options{Volume: 50, StartAt: time.Second}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stream, err := os.Open(clip)
			if err != nil {
				t.Fatalf("open clip: %v", err)
			}
			h, err := Play(stream, tc.opts)
			if err != nil {
				t.Fatalf("Play() error = %v", err)
			}
			t.Cleanup(h.Stop)

			frames := 0
			for {
				_, err := h.ProvideOpusFrame()
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Fatalf("ProvideOpusFrame() error = %v", err)
				}
				frames++
				if frames == 1 {
					h.SetVolume(20)
				}
			}
			if got := h.volumeApplied.Load(); got != 20 {
				t.Fatalf("ffmpeg confirmed volume %d, want 20", got)
			}
			if err := <-h.Done(); err != nil {
				t.Fatalf("Done() error = %v, want nil", err)
			}

			got := time.Duration(frames) * frameDuration
			want := clipLength - tc.opts.StartAt
			if diff := (got - want).Abs(); diff > 100*time.Millisecond {
				t.Fatalf("played %v of audio, want about %v", got, want)
			}
		})
	}
}

// startZMQPeer answers one volume command on a fresh socket at path, after
// release is closed, and reports the command.
func startZMQPeer(t *testing.T, path string, release <-chan struct{}) <-chan string {
	t.Helper()
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	commands := make(chan string, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		peer := &zmqReqClient{conn: conn}
		if err := peer.handshake(); err != nil {
			return
		}
		_, _, _ = peer.readFrame()
		command, _, err := peer.readFrame()
		if err != nil {
			return
		}
		<-release
		_ = peer.writeFrame(nil, true, false)
		_ = peer.writeFrame([]byte("0 Success"), false, false)
		commands <- string(command)
	}()
	return commands
}

func newVolumeTestHandle(t *testing.T) *Handle {
	t.Helper()
	h := &Handle{
		zmqSocket:    filepath.Join(t.TempDir(), "azmq.sock"),
		volumeSignal: make(chan struct{}, 1),
		cleanupDone:  make(chan struct{}),
	}
	h.volume.Store(100)
	h.volumeApplied.Store(100)
	t.Cleanup(func() { close(h.cleanupDone) })
	go h.volumeLoop()
	return h
}

func waitForVolume(t *testing.T, h *Handle, want int32) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for h.volumeApplied.Load() != want {
		if time.Now().After(deadline) {
			t.Fatalf("applied volume = %d, want %d", h.volumeApplied.Load(), want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestSetVolumeDoesNotWaitForFFmpeg(t *testing.T) {
	h := newVolumeTestHandle(t)
	release := make(chan struct{})
	startZMQPeer(t, h.zmqSocket, release)

	returned := make(chan struct{})
	go func() {
		h.SetVolume(50)
		close(returned)
	}()
	select {
	case <-returned:
	case <-time.After(time.Second):
		t.Fatal("SetVolume blocked on an ffmpeg that is not answering")
	}
	close(release)
	waitForVolume(t, h, 50)
}

func TestSetVolumeBeforeSocketExists(t *testing.T) {
	h := newVolumeTestHandle(t)
	h.SetVolume(20)
	time.Sleep(50 * time.Millisecond)

	release := make(chan struct{})
	close(release)
	commands := startZMQPeer(t, h.zmqSocket, release)
	waitForVolume(t, h, 20)
	if got := <-commands; got != "all volume 0.200000" {
		t.Fatalf("command = %q, want volume 0.2", got)
	}
}
