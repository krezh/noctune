package player

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/krezh/noctune/internal/config"
)

func newConnectedTestPlayer(current *Track, queue ...*Track) (*GuildPlayer, *blockingVoiceConn) {
	conn := &blockingVoiceConn{}
	gp := newQueueTestPlayer(current, queue...)
	gp.GuildID = "123"
	gp.voiceConn = conn
	gp.voiceChannelID = "456"
	return gp, conn
}

func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting until %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestIdleTimeoutWaitsForSearch(t *testing.T) {
	gp, conn := newConnectedTestPlayer(nil)
	gp.cfg = &config.Config{MaxQueueSize: 100, IdleDisconnectSeconds: 3600}
	l, ok := gp.BeginLoad(context.Background(), gp.ResolutionGeneration(), LoadSpec{Query: "song"})
	if !ok {
		t.Fatal("BeginLoad rejected current generation")
	}

	gp.idleTimeout()
	defer gp.cancelIdleTimer()
	if gp.Snapshot().VoiceChannelID == "" || l.Context().Err() != nil {
		t.Fatal("idle timeout disconnected during a search")
	}
	if gp.idleTimer == nil {
		t.Fatal("idle timer was not armed again")
	}
	if err := l.Add(&Track{ID: "song"}, 0); err != nil {
		t.Fatal(err)
	}
	l.Finish(nil)
	gp.idleTimeout()
	if gp.Snapshot().VoiceChannelID == "" {
		t.Fatal("idle timeout disconnected with a track queued")
	}

	gp.Clear()
	gp.idleTimeout()
	if gp.Snapshot().VoiceChannelID != "" || conn.closed.Load() != 1 {
		t.Fatal("idle timeout did not disconnect an idle player")
	}
}

func TestClearStopsLoadsButNotPlayback(t *testing.T) {
	handle := &stopRecordingHandle{}
	gp := newQueueTestPlayer(&Track{ID: "current"}, &Track{ID: "queued"})
	gp.handle = handle
	l, _ := gp.BeginLoad(context.Background(), gp.ResolutionGeneration(), LoadSpec{Query: "list", Multi: true})

	gp.Clear()
	if l.Context().Err() == nil {
		t.Fatal("Clear left the playlist loading")
	}
	if err := l.Add(&Track{ID: "late"}, 5); err == nil {
		t.Fatal("a canceled load refilled the queue")
	}
	l.Finish(context.Canceled)
	st := gp.Snapshot()
	if len(st.Queue) != 0 || st.LoadingPlaylist || len(gp.restoredLoads) != 0 {
		t.Fatalf("state after Clear = %+v", st)
	}
	if handle.stopped || st.Current == nil {
		t.Fatal("Clear stopped the current track")
	}
}

func TestVoiceMovedUpdatesChannel(t *testing.T) {
	gp, _ := newConnectedTestPlayer(nil)
	gp.VoiceMoved("789")
	if got := gp.Snapshot().VoiceChannelID; got != "789" {
		t.Fatalf("VoiceChannelID = %q, want 789", got)
	}
	disconnected := newQueueTestPlayer(nil)
	disconnected.VoiceMoved("789")
	if got := disconnected.Snapshot().VoiceChannelID; got != "" {
		t.Fatalf("a disconnected player recorded channel %q", got)
	}
}

func TestVoiceDisconnectedLeaves(t *testing.T) {
	gp, conn := newConnectedTestPlayer(nil, &Track{ID: "queued"})
	gp.VoiceDisconnected()
	waitUntil(t, "the player leaves", func() bool { return conn.closed.Load() == 1 })
	st := gp.Snapshot()
	if st.VoiceChannelID != "" || len(st.Queue) != 0 {
		t.Fatalf("state after being disconnected = %+v", st)
	}
}

func TestDisconnectedMidTrackDoesNotRejoin(t *testing.T) {
	current := &Track{ID: "current"}
	gp, conn := newConnectedTestPlayer(current)
	handle := &positionHandle{pos: 42 * time.Second}
	gp.handle = handle
	gp.inVoice = func() bool { return false }

	gp.handleVoiceLost(handle, current, 0, conn)
	if gp.restoreChannelID != "" || gp.voiceConn != nil || len(gp.queue) != 0 {
		t.Fatalf("player means to rejoin %q with %d tracks after being disconnected", gp.restoreChannelID, len(gp.queue))
	}
}

// restart saves gp and loads it into a new player, as a restart would.
func restart(t *testing.T, gp *GuildPlayer) *GuildPlayer {
	t.Helper()
	data, err := json.Marshal(gp.savedLocked())
	if err != nil {
		t.Fatal(err)
	}
	var saved savedGuild
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	restored := newQueueTestPlayer(nil)
	restored.restore(saved)
	return restored
}

func TestResumePointSurvivesRepeatedRestarts(t *testing.T) {
	gp := newQueueTestPlayer(&Track{ID: "t1", Title: "mix"}, &Track{ID: "t2", Title: "next"})
	gp.handle = &positionHandle{pos: 45 * time.Minute}
	gp.status = StatusPaused

	for range 3 {
		gp = restart(t, gp)
		if got := queueTitles(gp.queue); !slices.Equal(got, []string{"mix", "next"}) {
			t.Fatalf("queue = %v, want [mix next]", got)
		}
		if mix := gp.queue[0]; mix.startAt != 45*time.Minute || !mix.startPaused {
			t.Fatalf("startAt/startPaused = %v/%v, want 45m/true", mix.startAt, mix.startPaused)
		}
	}
}

func TestRestartWhileTrackIsStarting(t *testing.T) {
	gp := newQueueTestPlayer(&Track{ID: "t1", Title: "mix"})
	gp.status = StatusLoading
	gp.pendingPos = time.Minute
	gp.pendingPaused = true
	gp = restart(t, gp)
	if mix := gp.queue[0]; mix.startAt != time.Minute || !mix.startPaused {
		t.Fatalf("startAt/startPaused = %v/%v, want 1m/true", mix.startAt, mix.startPaused)
	}
}

func TestRestartRightAfterSeekKeepsOneCopy(t *testing.T) {
	gp := newQueueTestPlayer(&Track{ID: "t1", Title: "mix", Duration: time.Hour})
	gp.handle = &stopRecordingHandle{}
	if err := gp.Seek(time.Minute); err != nil {
		t.Fatal(err)
	}
	gp = restart(t, gp)
	if len(gp.queue) != 1 || gp.queue[0].startAt != time.Minute {
		t.Fatalf("queue after restart = %+v, want the track once at 1m", gp.queue)
	}
}

func TestRestoreReadsStateSavedByOlderVersions(t *testing.T) {
	var saved savedGuild
	if err := json.Unmarshal([]byte(`{"volume":50,"loop":"off","queue":[{"ID":"t7","Title":"old","Duration":1000}]}`), &saved); err != nil {
		t.Fatal(err)
	}
	gp := newQueueTestPlayer(nil)
	gp.restore(saved)
	if len(gp.queue) != 1 || gp.queue[0].Title != "old" || gp.queue[0].ID != "t7" {
		t.Fatalf("queue = %+v, want the saved track", gp.queue)
	}
}

func TestSubscribersEndOnLatestState(t *testing.T) {
	for range 200 {
		gp := newQueueTestPlayer(nil)
		ch, cancel := gp.Subscribe()
		var wg sync.WaitGroup
		for volume := range 8 {
			wg.Go(func() { _ = gp.SetVolume(volume) })
		}
		wg.Wait()
		if got, want := (<-ch).Volume, gp.Snapshot().Volume; got != want {
			t.Fatalf("subscriber was left with volume %d, want %d", got, want)
		}
		cancel()
	}
}
