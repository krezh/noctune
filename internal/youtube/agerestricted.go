package youtube

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"strings"
)

// ErrAgeRestricted reports a video YouTube only serves to signed-in adults.
var ErrAgeRestricted = errors.New("video is age-restricted")

// fallbackResults is how many search results Search considers when the top
// one is age-restricted.
const fallbackResults = 5

func isAgeRestricted(stderr string) bool {
	return strings.Contains(stderr, "confirm your age") ||
		strings.Contains(stderr, "age-restricted") ||
		strings.Contains(stderr, "age-verification")
}

// cookieArgs returns the yt-dlp arguments for a signed-in run and a function
// that removes the temporary files behind them. yt-dlp rewrites its cookie
// file on exit, so each run gets its own copy.
func (c *Client) cookieArgs() ([]string, func(), error) {
	src, err := os.Open(c.cookiesFile)
	if err != nil {
		return nil, nil, fmt.Errorf("open cookies file: %w", err)
	}
	defer func() { _ = src.Close() }()
	tmp, err := os.CreateTemp("", "noctune-cookies-*.txt")
	if err != nil {
		return nil, nil, fmt.Errorf("copy cookies file: %w", err)
	}
	remove := func() {
		if err := os.Remove(tmp.Name()); err != nil {
			log.Printf("youtube: remove cookies copy: %v", err)
		}
	}
	_, err = io.Copy(tmp, src)
	if err = errors.Join(err, tmp.Close()); err != nil {
		remove()
		return nil, nil, fmt.Errorf("copy cookies file: %w", err)
	}
	return []string{"--cookies", tmp.Name()}, remove, nil
}

// searchFallback returns the first playable result after the top one.
func (c *Client) searchFallback(ctx context.Context, query string) (*Result, error) {
	results, err := c.SearchList(ctx, query, fallbackResults)
	if err != nil {
		return nil, err
	}
	for _, r := range results[min(1, len(results)):] {
		res, err := c.run(ctx, r.WatchURL)
		if err == nil {
			log.Printf("youtube: top result for %q is age-restricted, using %s", query, res.WatchURL)
			return res, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	return nil, ErrAgeRestricted
}
