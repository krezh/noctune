package player

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/krezh/noctune/internal/config"
)

func TestHistoryPersistsAndPaginatesAcrossManagerRestarts(t *testing.T) {
	cfg := &config.Config{
		CacheDir:     t.TempDir(),
		MaxQueueSize: 500,
	}
	manager, err := NewManager(nil, unusedResolver{}, cfg)
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	guild, err := manager.Get("guild-1")
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}

	const trackCount = 75
	for i := range trackCount {
		guild.addHistory(NewTrack(
			fmt.Sprintf("Track %d", i),
			"Artist",
			"Album",
			"artwork",
			fmt.Sprintf("https://youtube.example/watch/%d", i),
			fmt.Sprintf("https://source.example/track/%d", i),
			0,
			SourceYouTube,
			"original requester",
			"original avatar",
		))
	}
	if err := manager.Close(context.Background()); err != nil {
		t.Fatalf("first Manager.Close() error = %v", err)
	}

	restarted, err := NewManager(nil, unusedResolver{}, cfg)
	if err != nil {
		t.Fatalf("restarted NewManager() error = %v", err)
	}
	t.Cleanup(func() {
		if err := restarted.Close(context.Background()); err != nil {
			t.Errorf("restarted Manager.Close() error = %v", err)
		}
	})
	restoredGuild, err := restarted.Get("guild-1")
	if err != nil {
		t.Fatalf("restarted Get() error = %v", err)
	}

	first, err := restoredGuild.History(HistoryQuery{Limit: 50})
	if err != nil {
		t.Fatalf("first History() error = %v", err)
	}
	if first.Total != trackCount || len(first.Entries) != 50 || first.NextCursor == 0 {
		t.Fatalf("first history page = total %d, entries %d, cursor %d", first.Total, len(first.Entries), first.NextCursor)
	}
	if got, want := first.Entries[0].Track.Title, "Track 74"; got != want {
		t.Errorf("newest history title = %q, want %q", got, want)
	}
	if got, want := first.Entries[49].Track.Title, "Track 25"; got != want {
		t.Errorf("first page oldest title = %q, want %q", got, want)
	}

	second, err := restoredGuild.History(HistoryQuery{Cursor: first.NextCursor, Limit: 50})
	if err != nil {
		t.Fatalf("second History() error = %v", err)
	}
	if second.Total != trackCount || len(second.Entries) != 25 || second.NextCursor != 0 {
		t.Fatalf("second history page = total %d, entries %d, cursor %d", second.Total, len(second.Entries), second.NextCursor)
	}
	if got, want := second.Entries[0].Track.Title, "Track 24"; got != want {
		t.Errorf("second page newest title = %q, want %q", got, want)
	}
	oldest := second.Entries[len(second.Entries)-1].Track
	if got, want := oldest.Title, "Track 0"; got != want {
		t.Errorf("oldest history title = %q, want %q", got, want)
	}

	if err := restoredGuild.Requeue(oldest.ID, "new requester", "new avatar"); err != nil {
		t.Fatalf("Requeue() error = %v", err)
	}
	queued := restoredGuild.Snapshot().Queue
	if len(queued) != 1 || queued[0].Title != oldest.Title || queued[0].RequestedBy != "new requester" {
		t.Fatalf("requeued track = %#v", queued)
	}
}

func TestHistoryFiltersByTimeAndSortsBothWays(t *testing.T) {
	manager, err := NewManager(nil, unusedResolver{}, &config.Config{CacheDir: t.TempDir(), MaxQueueSize: 500})
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	t.Cleanup(func() { _ = manager.Close(context.Background()) })
	guild, err := manager.Get("guild-1")
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}

	day1 := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
	day2 := day1.AddDate(0, 0, 1)
	day3 := day2.AddDate(0, 0, 1)
	plays := []time.Time{
		day1.Add(20 * time.Hour),
		day2.Add(18 * time.Hour),
		day2.Add(19 * time.Hour),
		day2.Add(21 * time.Hour),
		day3.Add(17 * time.Hour),
	}
	for i, at := range plays {
		manager.historyStore.now = func() time.Time { return at }
		guild.addHistory(NewTrack(fmt.Sprintf("Track %d", i), "Artist", "", "", fmt.Sprintf("https://youtube.example/%d", i), "", 0, SourceYouTube, "someone", ""))
	}

	newest, err := guild.History(HistoryQuery{Limit: 2, From: day2, To: day3})
	if err != nil {
		t.Fatalf("History(day 2, newest) error = %v", err)
	}
	if newest.Total != int64(len(plays)) || len(newest.Entries) != 2 || newest.NextCursor == 0 {
		t.Fatalf("day 2 newest page = total %d, entries %d, cursor %d", newest.Total, len(newest.Entries), newest.NextCursor)
	}
	if got := newest.Entries[0].Track.Title; got != "Track 3" {
		t.Errorf("day 2 newest first = %q, want Track 3", got)
	}
	if got, want := newest.Entries[0].PlayedAt, plays[3]; !got.Equal(want) {
		t.Errorf("PlayedAt = %v, want %v", got, want)
	}
	rest, err := guild.History(HistoryQuery{Cursor: newest.NextCursor, Limit: 2, From: day2, To: day3})
	if err != nil {
		t.Fatalf("History(day 2, newest, page 2) error = %v", err)
	}
	if len(rest.Entries) != 1 || rest.Entries[0].Track.Title != "Track 1" || rest.NextCursor != 0 {
		t.Fatalf("day 2 second page = %d entries, cursor %d", len(rest.Entries), rest.NextCursor)
	}

	oldest, err := guild.History(HistoryQuery{Limit: 10, Ascending: true})
	if err != nil {
		t.Fatalf("History(oldest) error = %v", err)
	}
	if len(oldest.Entries) != len(plays) || oldest.Entries[0].Track.Title != "Track 0" || oldest.Entries[4].Track.Title != "Track 4" {
		t.Fatalf("oldest-first order wrong: %d entries", len(oldest.Entries))
	}
	ascPage, err := guild.History(HistoryQuery{Limit: 2, Ascending: true})
	if err != nil {
		t.Fatalf("History(oldest, page 1) error = %v", err)
	}
	ascNext, err := guild.History(HistoryQuery{Cursor: ascPage.NextCursor, Limit: 2, Ascending: true})
	if err != nil {
		t.Fatalf("History(oldest, page 2) error = %v", err)
	}
	if got := ascNext.Entries[0].Track.Title; got != "Track 2" {
		t.Errorf("oldest-first page 2 starts at %q, want Track 2", got)
	}

	for _, tc := range []struct {
		from, to time.Time
		want     int64
	}{{day1, day2, 1}, {day2, day3, 3}, {day3, day3.AddDate(0, 0, 1), 1}, {day3.AddDate(0, 0, 1), day3.AddDate(0, 0, 2), 0}} {
		got, err := guild.HistoryCount(tc.from, tc.to)
		if err != nil {
			t.Fatalf("HistoryCount() error = %v", err)
		}
		if got != tc.want {
			t.Errorf("HistoryCount(%s) = %d, want %d", tc.from.Format("2006-01-02"), got, tc.want)
		}
	}
}
