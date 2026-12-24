package spotify

import "testing"

func TestParseURL(t *testing.T) {
	for _, tc := range []struct {
		input, kind, id string
		ok              bool
	}{
		{"https://open.spotify.com/track/abc?si=x", "track", "abc", true},
		{"https://open.spotify.com/intl-de/track/abc", "track", "abc", true},
		{"https://open.spotify.com/intl-pt/playlist/abc", "playlist", "abc", true},
		{"spotify:album:abc", "album", "abc", true},
		{"https://open.spotify.com/intl-de", "", "", false},
		{"https://open.spotify.com/artist/abc", "", "", false},
		{"https://open.spotify.com/", "", "", false},
		{"some song", "", "", false},
	} {
		kind, id, ok := ParseURL(tc.input)
		if kind != tc.kind || id != tc.id || ok != tc.ok {
			t.Errorf("ParseURL(%q) = %q, %q, %v", tc.input, kind, id, ok)
		}
	}
}
