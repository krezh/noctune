package youtube

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestOpenStreamReportsProcessFailureWithoutStderr(t *testing.T) {
	dir := t.TempDir()
	ytDlp := filepath.Join(dir, "yt-dlp")
	if err := os.WriteFile(ytDlp, []byte("#!/bin/sh\nexit 42\n"), 0o755); err != nil {
		t.Fatalf("write fake yt-dlp: %v", err)
	}

	stream, err := New(Options{YtDlpPath: ytDlp, MaxProcesses: 1}).OpenStream(context.Background(), "https://www.youtube.com/watch?v=test")
	if err != nil {
		t.Fatalf("OpenStream() error = %v", err)
	}
	if _, err := io.ReadAll(stream); err != nil {
		t.Fatalf("read stream: %v", err)
	}
	if err := stream.Close(); err == nil || !strings.Contains(err.Error(), "exit status 42") {
		t.Fatalf("Close() error = %v, want yt-dlp exit failure", err)
	}
}

func TestOpenStreamReportsProcessFailureWithStderrBeforeEOF(t *testing.T) {
	dir := t.TempDir()
	ytDlp := filepath.Join(dir, "yt-dlp")
	if err := os.WriteFile(ytDlp, []byte("#!/bin/sh\necho 'HTTP Error 403: Forbidden' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatalf("write fake yt-dlp: %v", err)
	}

	stream, err := New(Options{YtDlpPath: ytDlp, MaxProcesses: 1}).OpenStream(context.Background(), "https://www.youtube.com/watch?v=test")
	if err != nil {
		t.Fatalf("OpenStream() error = %v", err)
	}
	buf := make([]byte, 16)
	_, _ = stream.Read(buf)
	if err := stream.Close(); err == nil || !strings.Contains(err.Error(), "HTTP Error 403: Forbidden") {
		t.Fatalf("Close() error = %v, want yt-dlp stderr error message", err)
	}
}

func TestOpenStreamEnablesJSRuntime(t *testing.T) {
	dir := t.TempDir()
	ytDlp := filepath.Join(dir, "yt-dlp")
	if err := os.WriteFile(ytDlp, []byte("#!/bin/sh\necho \"$*\"\n"), 0o755); err != nil {
		t.Fatalf("write fake yt-dlp: %v", err)
	}

	stream, err := New(Options{YtDlpPath: ytDlp, MaxProcesses: 1}).OpenStream(context.Background(), "https://www.youtube.com/watch?v=test")
	if err != nil {
		t.Fatalf("OpenStream() error = %v", err)
	}
	defer func() { _ = stream.Close() }()

	out, err := io.ReadAll(stream)
	if err != nil {
		t.Fatalf("read stream: %v", err)
	}
	if !strings.Contains(string(out), "--js-runtimes "+jsRuntime) {
		t.Errorf("OpenStream did not enable the %s JS runtime, got: %s", jsRuntime, string(out))
	}
	if strings.Contains(string(out), "player_client") {
		t.Errorf("OpenStream should leave player client selection to yt-dlp, got: %s", string(out))
	}
}

// fakeYtDlp writes a stand-in yt-dlp that counts its runs in a file next
// to it and then runs body.
func fakeYtDlp(t *testing.T, body string) (path, runs string) {
	t.Helper()
	dir := t.TempDir()
	path = filepath.Join(dir, "yt-dlp")
	runs = filepath.Join(dir, "runs")
	script := "#!/bin/sh\necho run >> '" + runs + "'\n" + body + "\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake yt-dlp: %v", err)
	}
	return path, runs
}

func runCount(t *testing.T, runs string) int {
	t.Helper()
	b, err := os.ReadFile(runs)
	if errors.Is(err, os.ErrNotExist) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(b), "run")
}

func TestDownloadIsPublishedToCache(t *testing.T) {
	ytDlp, _ := fakeYtDlp(t, "printf 'fake opus bytes'")
	cacheDir := filepath.Join(t.TempDir(), "cache")
	client := New(Options{YtDlpPath: ytDlp, CacheDir: cacheDir, CacheMaxBytes: 1024, MaxProcesses: 1})
	watchURL := "https://www.youtube.com/watch?v=test"

	stream, err := client.OpenStream(context.Background(), watchURL)
	if err != nil {
		t.Fatalf("OpenStream() error = %v", err)
	}
	got, err := io.ReadAll(stream)
	if err != nil || string(got) != "fake opus bytes" {
		t.Fatalf("read = %q, %v", got, err)
	}
	if err := stream.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	cached, err := os.ReadFile(client.cachePath(watchURL))
	if err != nil || string(cached) != "fake opus bytes" {
		t.Fatalf("cache file = %q, %v", cached, err)
	}
	entries, _ := os.ReadDir(cacheDir)
	if len(entries) != 1 {
		t.Fatalf("expected only the finished cache file, got %v", entries)
	}
}

func TestStreamsShareOneDownload(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	ytDlp, runs := fakeYtDlp(t, "printf 'first '\nsleep 0.3\nprintf 'second'")
	client := New(Options{YtDlpPath: ytDlp, MaxProcesses: 4})
	watchURL := "https://www.youtube.com/watch?v=test"

	a, err := client.OpenStream(context.Background(), watchURL)
	if err != nil {
		t.Fatal(err)
	}
	b, err := client.OpenStream(context.Background(), watchURL)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []io.ReadCloser{a, b} {
		got, err := io.ReadAll(s)
		if err != nil || string(got) != "first second" {
			t.Fatalf("read = %q, %v; want the whole download, waiting for the part still arriving", got, err)
		}
		if err := s.Close(); err != nil {
			t.Fatalf("Close() error = %v", err)
		}
	}
	if n := runCount(t, runs); n != 1 {
		t.Fatalf("yt-dlp ran %d times, want 1", n)
	}
	leftovers, _ := os.ReadDir(streamsDir())
	if len(leftovers) != 0 {
		t.Fatalf("download file left behind with caching disabled: %v", leftovers)
	}
}

func TestReopenedStreamResumesDownload(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	ytDlp, runs := fakeYtDlp(t, "printf 'head '\nsleep 0.3\nprintf 'tail'")
	client := New(Options{YtDlpPath: ytDlp, MaxProcesses: 2})
	watchURL := "https://www.youtube.com/watch?v=test"

	first, err := client.OpenStream(context.Background(), watchURL)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4)
	if _, err := first.Read(buf); err != nil {
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}

	second, err := client.OpenStream(context.Background(), watchURL)
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(second)
	_ = second.Close()
	if err != nil || string(got) != "head tail" {
		t.Fatalf("reopened stream read %q, %v; want it from the first byte", got, err)
	}
	if n := runCount(t, runs); n != 1 {
		t.Fatalf("yt-dlp ran %d times, want the reopened stream to reuse the running download", n)
	}
}

func TestAbandonedDownloadStops(t *testing.T) {
	cacheDir := filepath.Join(t.TempDir(), "cache")
	ytDlp, runs := fakeYtDlp(t, "printf 'start'\nexec sleep 30")
	client := New(Options{YtDlpPath: ytDlp, CacheDir: cacheDir, CacheMaxBytes: 1024, MaxProcesses: 1})
	client.linger = 50 * time.Millisecond
	watchURL := "https://www.youtube.com/watch?v=test"

	stream, err := client.OpenStream(context.Background(), watchURL)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 5)
	if _, err := io.ReadFull(stream, buf); err != nil {
		t.Fatal(err)
	}
	if err := stream.Close(); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for {
		client.dlMu.Lock()
		running := len(client.downloads)
		client.dlMu.Unlock()
		entries, _ := os.ReadDir(cacheDir)
		if running == 0 && len(entries) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("abandoned download still running (%d) or left files %v", running, entries)
		}
		time.Sleep(20 * time.Millisecond)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	again, err := client.OpenStream(ctx, watchURL)
	if err != nil {
		t.Fatalf("OpenStream after abandon: %v (process slot not released?)", err)
	}
	defer func() { _ = again.Close() }()
	for runCount(t, runs) < 2 {
		if time.Now().After(deadline) {
			t.Fatalf("yt-dlp ran %d times, want a fresh download after the old one was stopped", runCount(t, runs))
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestAbandonedDownloadKillsHelperProcesses(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	ytDlp, _ := fakeYtDlp(t, "printf 'start'\nsleep 30 &\nwait")
	client := New(Options{YtDlpPath: ytDlp, MaxProcesses: 1})
	client.linger = 10 * time.Millisecond

	stream, err := client.OpenStream(context.Background(), "https://www.youtube.com/watch?v=live")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(stream, make([]byte, 5)); err != nil {
		t.Fatal(err)
	}
	if err := stream.Close(); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	release, err := client.acquireProcess(ctx)
	if err != nil {
		t.Fatal("process slot still held: the helper kept the download running")
	}
	release()
}

func TestStreamReadStopsWithContext(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	ytDlp, _ := fakeYtDlp(t, "exec sleep 30")
	client := New(Options{YtDlpPath: ytDlp, MaxProcesses: 1})
	client.linger = 10 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	stream, err := client.OpenStream(ctx, "https://www.youtube.com/watch?v=test")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stream.Close() }()
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()
	if _, err := stream.Read(make([]byte, 8)); !errors.Is(err, context.Canceled) {
		t.Fatalf("Read() error = %v, want context.Canceled once the caller gives up", err)
	}
}

func TestCachePathEmptyWhenCachingDisabled(t *testing.T) {
	c := New(Options{YtDlpPath: "yt-dlp", MaxProcesses: 1})
	if got := c.cachePath("https://www.youtube.com/watch?v=abc"); got != "" {
		t.Fatalf("cachePath() = %q, want empty when cacheDir is unset", got)
	}
}

func TestCachePathStableAndDistinct(t *testing.T) {
	c := New(Options{YtDlpPath: "yt-dlp", CacheDir: t.TempDir(), CacheMaxBytes: 1024, MaxProcesses: 1})
	a := c.cachePath("https://www.youtube.com/watch?v=aaa")
	b := c.cachePath("https://www.youtube.com/watch?v=aaa")
	if a != b {
		t.Fatalf("cachePath() not stable for the same URL: %q != %q", a, b)
	}
	other := c.cachePath("https://www.youtube.com/watch?v=bbb")
	if a == other {
		t.Fatalf("cachePath() collided for different URLs: %q", a)
	}
}
func TestFailedDownloadIsNotCached(t *testing.T) {
	dir := t.TempDir()
	ytDlp := filepath.Join(dir, "yt-dlp")
	if err := os.WriteFile(ytDlp, []byte("#!/bin/sh\nprintf 'partial audio'\nexit 42\n"), 0o755); err != nil {
		t.Fatalf("write fake yt-dlp: %v", err)
	}
	client := New(Options{
		YtDlpPath:     ytDlp,
		CacheDir:      filepath.Join(dir, "cache"),
		CacheMaxBytes: 1024,
		MaxProcesses:  1,
	})
	watchURL := "https://www.youtube.com/watch?v=test"
	stream, err := client.OpenStream(context.Background(), watchURL)
	if err != nil {
		t.Fatalf("OpenStream() error = %v", err)
	}
	if _, err := io.ReadAll(stream); err != nil {
		t.Fatalf("read stream: %v", err)
	}
	if err := stream.Close(); err == nil {
		t.Fatal("Close() succeeded after yt-dlp failed")
	}
	if _, err := os.Stat(client.cachePath(watchURL)); !os.IsNotExist(err) {
		t.Fatalf("failed download was published to cache: %v", err)
	}
}

func TestCacheLimitEvictsOldestEntry(t *testing.T) {
	dir := t.TempDir()
	client := New(Options{CacheDir: dir, CacheMaxBytes: 5, MaxProcesses: 1})
	oldPath := filepath.Join(dir, "old.audio")
	newPath := filepath.Join(dir, "new.audio")
	if err := os.WriteFile(oldPath, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newPath, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-time.Hour)
	if err := os.Chtimes(oldPath, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	if err := client.enforceCacheLimit(); err != nil {
		t.Fatalf("enforceCacheLimit() error = %v", err)
	}
	if _, err := os.Stat(oldPath); !os.IsNotExist(err) {
		t.Fatalf("oldest cache entry was not evicted: %v", err)
	}
	if _, err := os.Stat(newPath); err != nil {
		t.Fatalf("newest cache entry was evicted: %v", err)
	}
}

func TestProcessLimitHonorsContext(t *testing.T) {
	client := New(Options{MaxProcesses: 1})
	release, err := client.acquireProcess(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if _, err := client.acquireProcess(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("acquireProcess() error = %v, want deadline exceeded", err)
	}
}

func TestCallerCancellationIsReported(t *testing.T) {
	ytDlp, runs := fakeYtDlp(t, "exec sleep 30")
	client := New(Options{YtDlpPath: ytDlp, MaxProcesses: 3})
	for name, call := range map[string]func(context.Context) error{
		"lookup": func(ctx context.Context) error { _, err := client.Search(ctx, "q"); return err },
		"list":   func(ctx context.Context) error { _, err := client.SearchList(ctx, "q", 5); return err },
		"playlist": func(ctx context.Context) error {
			return client.ResolvePlaylistEach(ctx, "https://youtube.com/playlist?list=x", 0, func(*Result, int) error { return nil })
		},
	} {
		t.Run(name, func(t *testing.T) {
			before := runCount(t, runs)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			go func() {
				for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
					if b, _ := os.ReadFile(runs); strings.Count(string(b), "run") > before {
						break
					}
				}
				cancel()
			}()
			if err := call(ctx); !errors.Is(err, context.Canceled) {
				t.Fatalf("error = %v, want context.Canceled", err)
			}
		})
	}
}
