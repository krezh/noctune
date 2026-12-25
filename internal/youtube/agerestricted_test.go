package youtube

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

const ageError = "echo 'ERROR: [youtube] x: Sign in to confirm your age.' >&2; exit 1"

// needsCookies plays only when given cookies, and overwrites the file it was
// given like yt-dlp does.
const needsCookies = `
while [ $# -gt 0 ]; do
  if [ "$1" = --cookies ]; then
    grep -q secret "$2" || exit 3
    echo rewritten > "$2"
    printf '{"id":"gated","title":"Gated"}'
    exit 0
  fi
  shift
done
` + ageError

func cookieClient(t *testing.T, body string) (*Client, string, string) {
	t.Helper()
	t.Setenv("TMPDIR", t.TempDir())
	cookies := filepath.Join(t.TempDir(), "cookies.txt")
	if err := os.WriteFile(cookies, []byte("secret"), 0o400); err != nil {
		t.Fatal(err)
	}
	ytDlp, runs := fakeYtDlp(t, body)
	return New(Options{YtDlpPath: ytDlp, MaxProcesses: 1, CookiesFile: cookies}), cookies, runs
}

func checkCookiesUntouched(t *testing.T, cookies string) {
	t.Helper()
	if b, err := os.ReadFile(cookies); err != nil || string(b) != "secret" {
		t.Errorf("cookies file = %q, %v, want it unchanged", b, err)
	}
	if left, _ := filepath.Glob(filepath.Join(os.TempDir(), "noctune-cookies-*")); len(left) != 0 {
		t.Errorf("cookie copies left behind: %v", left)
	}
}

func TestResolveRetriesAgeRestrictedWithCookies(t *testing.T) {
	c, cookies, runs := cookieClient(t, needsCookies)
	res, err := c.Resolve(context.Background(), "https://youtu.be/gated")
	if err != nil || res.ID != "gated" {
		t.Fatalf("Resolve() = %+v, %v", res, err)
	}
	if n := runCount(t, runs); n != 2 {
		t.Errorf("yt-dlp ran %d times, want 2", n)
	}
	checkCookiesUntouched(t, cookies)
}

func TestStreamRetriesAgeRestrictedWithCookies(t *testing.T) {
	c, cookies, _ := cookieClient(t, needsCookies)
	stream, err := c.OpenStream(context.Background(), "https://youtu.be/gated")
	if err != nil {
		t.Fatal(err)
	}
	if b, err := io.ReadAll(stream); err != nil || len(b) == 0 {
		t.Fatalf("read = %q, %v", b, err)
	}
	if err := stream.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	checkCookiesUntouched(t, cookies)
}

func TestCookiesAreOnlyUsedForAgeRestriction(t *testing.T) {
	c, _, runs := cookieClient(t, "echo 'ERROR: Video unavailable' >&2; exit 1")
	if _, err := c.Resolve(context.Background(), "https://youtu.be/gone"); err == nil || errors.Is(err, ErrAgeRestricted) {
		t.Fatalf("Resolve() error = %v", err)
	}
	if n := runCount(t, runs); n != 1 {
		t.Errorf("yt-dlp ran %d times, want 1", n)
	}
}

func TestResolveReportsAgeRestriction(t *testing.T) {
	ytDlp, _ := fakeYtDlp(t, ageError)
	_, err := New(Options{YtDlpPath: ytDlp}).Resolve(context.Background(), "https://youtu.be/gated")
	if !errors.Is(err, ErrAgeRestricted) {
		t.Fatalf("Resolve() error = %v, want ErrAgeRestricted", err)
	}
}

func TestSearchFallsBackPastAgeRestrictedResults(t *testing.T) {
	ytDlp, _ := fakeYtDlp(t, `
for a; do last=$a; done
case "$last" in
  ytsearch5:*) printf '{"id":"a"}\n{"id":"b"}\n{"id":"c"}\n' ;;
  *v=c) printf '{"id":"c","title":"Playable"}' ;;
  *) `+ageError+` ;;
esac`)
	res, err := New(Options{YtDlpPath: ytDlp}).Search(context.Background(), "song")
	if err != nil || res.ID != "c" {
		t.Fatalf("Search() = %+v, %v, want result c", res, err)
	}
}
