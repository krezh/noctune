package youtube

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// downloadLinger is how long a download keeps running with nobody reading
// it. A seek closes the old stream and opens a new one for the same track
// a moment later; lingering lets the new stream pick up the download
// instead of starting over from the first byte.
const downloadLinger = 20 * time.Second

// download is one yt-dlp fetch of a track's audio into a file. It runs at
// full network speed rather than at the pace of playback, and every stream
// opened for the track reads the file as it grows, so seeking ahead only
// waits for bytes that haven't arrived yet instead of re-downloading from
// the start.
type download struct {
	c         *Client
	key       string
	path      string
	finalPath string
	cancel    context.CancelFunc

	mu      sync.Mutex
	cond    *sync.Cond
	size    int64
	done    bool
	err     error
	readers int
	idle    *time.Timer
	removed bool
}

// streamsDir holds in-progress downloads when the disk cache is disabled.
func streamsDir() string {
	return filepath.Join(os.TempDir(), "noctune-streams")
}

// openDownload returns a stream reading the shared download for watchURL,
// starting the download if none is running.
func (c *Client) openDownload(ctx context.Context, watchURL, finalPath string) (io.ReadCloser, error) {
	c.dlMu.Lock()
	d := c.downloads[watchURL]
	if d == nil {
		c.dlMu.Unlock()
		release, err := c.acquireProcess(ctx)
		if err != nil {
			return nil, err
		}
		c.dlMu.Lock()
		if d = c.downloads[watchURL]; d != nil {
			release()
		} else {
			d, err = c.startDownload(watchURL, finalPath, release)
			if err != nil {
				c.dlMu.Unlock()
				release()
				return nil, err
			}
			c.downloads[watchURL] = d
		}
	}
	f, err := d.attach()
	c.dlMu.Unlock()
	if err != nil {
		return nil, err
	}
	r := &downloadReader{d: d, f: f, ctx: ctx}
	r.stopWake = context.AfterFunc(ctx, func() {
		d.mu.Lock()
		d.cond.Broadcast()
		d.mu.Unlock()
	})
	return r, nil
}

func (c *Client) startDownload(watchURL, finalPath string, release func()) (*download, error) {
	dir := streamsDir()
	pattern := "stream-*.audio.tmp"
	if finalPath != "" {
		dir = filepath.Dir(finalPath)
		pattern = filepath.Base(finalPath) + ".tmp*"
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("download dir: %w", err)
	}
	file, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return nil, fmt.Errorf("download file: %w", err)
	}

	dctx, cancel := context.WithCancel(context.Background())
	p, err := c.startStream(dctx, watchURL)
	if err != nil {
		cancel()
		_ = file.Close()
		_ = os.Remove(file.Name())
		return nil, err
	}

	d := &download{c: c, key: watchURL, path: file.Name(), finalPath: finalPath, cancel: cancel}
	d.cond = sync.NewCond(&d.mu)
	go d.run(dctx, p, file, release)
	return d, nil
}

// streamProcess is a yt-dlp run writing a track's audio to stdout.
type streamProcess struct {
	cmd    *exec.Cmd
	stdout io.Reader
	stderr bytes.Buffer
}

func (c *Client) startStream(ctx context.Context, watchURL string, extra ...string) (*streamProcess, error) {
	args := append([]string{
		"--js-runtimes", jsRuntime,
		"-f", "bestaudio/best",
		"-o", "-",
		"--no-playlist",
		"--quiet",
	}, extra...)
	p := &streamProcess{cmd: c.command(ctx, append(args, watchURL)...)}
	stdout, err := p.cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("yt-dlp stdout pipe: %w", err)
	}
	p.stdout = stdout
	p.cmd.Stderr = &p.stderr
	if err := p.cmd.Start(); err != nil {
		return nil, fmt.Errorf("start yt-dlp stream: %w", err)
	}
	return p, nil
}

func (d *download) run(ctx context.Context, p *streamProcess, file *os.File, release func()) {
	defer release()
	err := d.fetch(ctx, p, file)
	if errors.Is(err, ErrAgeRestricted) && d.c.cookiesFile != "" && d.size == 0 {
		err = d.fetchWithCookies(ctx, file)
	}
	_ = file.Close()
	d.finish(err)
}

func (d *download) fetchWithCookies(ctx context.Context, file *os.File) error {
	cookies, remove, err := d.c.cookieArgs()
	if err != nil {
		return errors.Join(ErrAgeRestricted, err)
	}
	defer remove()
	p, err := d.c.startStream(ctx, d.key, cookies...)
	if err != nil {
		return err
	}
	return d.fetch(ctx, p, file)
}

// fetch copies p's output to file until it exits and returns why it failed.
func (d *download) fetch(ctx context.Context, p *streamProcess, file *os.File) error {
	buf := make([]byte, 64*1024)
	var writeErr error
	for {
		n, err := p.stdout.Read(buf)
		if n > 0 && writeErr == nil {
			if _, werr := file.Write(buf[:n]); werr != nil {
				writeErr = fmt.Errorf("write download: %w", werr)
				d.cancel()
			} else {
				d.mu.Lock()
				d.size += int64(n)
				d.cond.Broadcast()
				d.mu.Unlock()
			}
		}
		if err != nil {
			break
		}
	}
	waitErr := p.cmd.Wait()
	switch {
	case writeErr != nil:
		return writeErr
	case ctx.Err() != nil:
		return ctx.Err()
	case waitErr != nil:
		return commandError(ctx, "stream", waitErr, strings.TrimSpace(p.stderr.String()))
	}
	return nil
}

// finish publishes a successful download to the cache and wakes its readers.
func (d *download) finish(err error) {
	published := false
	if err == nil && d.finalPath != "" {
		if ferr := d.c.finalizeCache(d.path, d.finalPath); ferr != nil {
			log.Printf("youtube: cache finalize: %v", ferr)
		} else {
			published = true
		}
	}

	d.c.dlMu.Lock()
	if d.c.downloads[d.key] == d {
		delete(d.c.downloads, d.key)
	}
	d.c.dlMu.Unlock()

	d.mu.Lock()
	d.done = true
	d.err = err
	if published {
		d.removed = true
	}
	if d.idle != nil {
		d.idle.Stop()
	}
	d.cond.Broadcast()
	d.removeIfUnusedLocked()
	d.mu.Unlock()
}

// attach registers a new reader. Must be called with c.dlMu held, so a
// download can't be torn down between being found and being attached to.
func (d *download) attach() (*os.File, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	f, err := os.Open(d.path)
	if err != nil && d.finalPath != "" {
		f, err = os.Open(d.finalPath)
	}
	if err != nil {
		return nil, fmt.Errorf("open download: %w", err)
	}
	d.readers++
	if d.idle != nil {
		d.idle.Stop()
		d.idle = nil
	}
	return f, nil
}

func (d *download) detach() {
	d.c.dlMu.Lock()
	defer d.c.dlMu.Unlock()
	d.mu.Lock()
	defer d.mu.Unlock()
	d.readers--
	if d.readers > 0 {
		return
	}
	if d.done {
		d.removeIfUnusedLocked()
		return
	}
	d.idle = time.AfterFunc(d.c.linger, d.abandon)
}

// abandon stops a download nobody has read for the linger period.
func (d *download) abandon() {
	d.c.dlMu.Lock()
	d.mu.Lock()
	if d.readers > 0 || d.done {
		d.mu.Unlock()
		d.c.dlMu.Unlock()
		return
	}
	if d.c.downloads[d.key] == d {
		delete(d.c.downloads, d.key)
	}
	d.mu.Unlock()
	d.c.dlMu.Unlock()
	d.cancel()
}

// removeIfUnusedLocked deletes a finished download's file once nothing
// reads it, unless it was published to the cache. Must hold d.mu.
func (d *download) removeIfUnusedLocked() {
	if !d.done || d.readers > 0 || d.removed {
		return
	}
	d.removed = true
	if err := os.Remove(d.path); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("youtube: remove download file: %v", err)
	}
}

// downloadReader reads a download's file from the start, waiting for more
// bytes when it catches up with the download. Like a plain process pipe,
// it ends with io.EOF either way and reports a failed download on Close.
type downloadReader struct {
	d        *download
	f        *os.File
	ctx      context.Context
	stopWake func() bool
	off      int64

	closeOnce sync.Once
	closed    bool
}

func (r *downloadReader) Read(p []byte) (int, error) {
	for {
		n, err := r.f.Read(p)
		if n > 0 {
			r.off += int64(n)
			return n, nil
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return 0, err
		}
		d := r.d
		d.mu.Lock()
		for !d.done && d.size <= r.off && !r.closed && r.ctx.Err() == nil {
			d.cond.Wait()
		}
		closed, done, size := r.closed, d.done, d.size
		d.mu.Unlock()
		switch {
		case closed:
			return 0, os.ErrClosed
		case r.ctx.Err() != nil:
			return 0, r.ctx.Err()
		case r.off < size:
			continue
		case done:
			return 0, io.EOF
		}
	}
}

func (r *downloadReader) Close() error {
	var err error
	r.closeOnce.Do(func() {
		r.stopWake()
		d := r.d
		d.mu.Lock()
		r.closed = true
		d.cond.Broadcast()
		if d.done && d.err != nil && !errors.Is(d.err, context.Canceled) {
			err = d.err
		}
		d.mu.Unlock()
		_ = r.f.Close()
		d.detach()
	})
	return err
}
