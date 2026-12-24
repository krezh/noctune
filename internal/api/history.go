package api

import (
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/krezh/noctune/internal/player"
)

const (
	tzCookie         = "noctune_tz"
	historyStripDays = 14
	historyBarHeight = 22
	historyDayLayout = "2006-01-02"
)

// HistoryDay is a day-group header in the history list.
type HistoryDay struct {
	Key   string
	Label string
	Count int64
	Today bool
}

// HistoryStripDay is one bar of the plays-per-day strip.
type HistoryStripDay struct {
	Key     string
	Initial string
	Date    int
	Count   int64
	Height  int
	Today   bool
	Active  bool
	Week    bool
	Title   string
}

// HistoryItem is one rendered row of the history list, preceded by a day
// header when it starts a new day.
type HistoryItem struct {
	Head     *HistoryDay
	Entry    player.HistoryEntry
	Time     string
	FullTime string
	ISO      string
}

// HistoryView is the display-ready history section: one page of entries
// grouped by day in the viewer's time zone, plus the day strip and the
// active day filter and sort order.
type HistoryView struct {
	Total      int64
	Day        string
	DayLabel   string
	Order      string
	Strip      []HistoryStripDay
	StripStart string
	Items      []HistoryItem
	NextCursor int64
	LastDay    string
	MaxDate    string
	// Live marks the unfiltered newest-first render pushed over SSE, which
	// the page swaps in only while that view is the one showing.
	Live bool
}

// historyRequest is a parsed history view request.
type historyRequest struct {
	loc     *time.Location
	day     string
	dayAt   time.Time
	order   string
	cursor  int64
	prevDay string
}

// historyLocation is the viewer's time zone, which the page reports in the
// noctune_tz cookie, falling back to the server's.
func historyLocation(r *http.Request) *time.Location {
	if c, err := r.Cookie(tzCookie); err == nil && c.Value != "" {
		// app.js percent-encodes the value, which net/http leaves as is.
		if name, err := url.QueryUnescape(c.Value); err == nil {
			if loc, err := time.LoadLocation(name); err == nil {
				return loc
			}
		}
	}
	return time.Local
}

func parseHistoryRequest(r *http.Request) (historyRequest, error) {
	q := r.URL.Query()
	req := historyRequest{loc: historyLocation(r), order: "desc", prevDay: q.Get("last")}
	if o := q.Get("order"); o != "" {
		if o != "asc" && o != "desc" {
			return historyRequest{}, fmt.Errorf("invalid order %q", o)
		}
		req.order = o
	}
	if d := q.Get("day"); d != "" {
		at, err := time.ParseInLocation(historyDayLayout, d, req.loc)
		if err != nil {
			return historyRequest{}, fmt.Errorf("invalid day %q", d)
		}
		req.day, req.dayAt = d, at
	}
	if c := q.Get("cursor"); c != "" {
		n, err := strconv.ParseInt(c, 10, 64)
		if err != nil || n <= 0 {
			return historyRequest{}, fmt.Errorf("invalid history cursor")
		}
		req.cursor = n
	}
	return req, nil
}

func startOfDay(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, t.Location())
}

func dayLabel(day, today time.Time) string {
	base := day.Format("Mon 2 Jan")
	if day.Year() != today.Year() {
		base = day.Format("Mon 2 Jan 2006")
	}
	switch {
	case day.Equal(today):
		return "Today · " + base
	case day.Equal(today.AddDate(0, 0, -1)):
		return "Yesterday · " + base
	}
	return base
}

func buildHistoryView(gp *player.GuildPlayer, req historyRequest, now time.Time) (HistoryView, error) {
	today := startOfDay(now.In(req.loc))
	view := HistoryView{
		Day:     req.day,
		Order:   req.order,
		MaxDate: today.Format(historyDayLayout),
	}

	q := player.HistoryQuery{Cursor: req.cursor, Limit: historyPageSize, Ascending: req.order == "asc"}
	if req.day != "" {
		q.From = req.dayAt
		q.To = req.dayAt.AddDate(0, 0, 1)
		view.DayLabel = dayLabel(req.dayAt, today)
	}
	page, err := gp.History(q)
	if err != nil {
		return HistoryView{}, err
	}
	view.Total = page.Total
	view.NextCursor = page.NextCursor

	counts := map[string]int64{}
	countDay := func(day time.Time) (int64, error) {
		key := day.Format(historyDayLayout)
		if n, ok := counts[key]; ok {
			return n, nil
		}
		n, err := gp.HistoryCount(day, day.AddDate(0, 0, 1))
		if err != nil {
			return 0, err
		}
		counts[key] = n
		return n, nil
	}

	prev := req.prevDay
	for _, entry := range page.Entries {
		local := entry.PlayedAt.In(req.loc)
		item := HistoryItem{
			Entry:    entry,
			Time:     local.Format("15:04"),
			FullTime: local.Format("Mon 2 Jan 2006, 15:04"),
			ISO:      entry.PlayedAt.UTC().Format(time.RFC3339),
		}
		day := startOfDay(local)
		key := day.Format(historyDayLayout)
		if key != prev {
			n, err := countDay(day)
			if err != nil {
				return HistoryView{}, err
			}
			item.Head = &HistoryDay{Key: key, Label: dayLabel(day, today), Count: n, Today: day.Equal(today)}
			prev = key
		}
		view.Items = append(view.Items, item)
	}
	view.LastDay = prev

	if req.cursor == 0 {
		var maxCount int64
		strip := make([]HistoryStripDay, 0, historyStripDays)
		for back := historyStripDays - 1; back >= 0; back-- {
			day := today.AddDate(0, 0, -back)
			n, err := countDay(day)
			if err != nil {
				return HistoryView{}, err
			}
			maxCount = max(maxCount, n)
			key := day.Format(historyDayLayout)
			initial := day.Format("Mon")[:1]
			if back == 0 {
				initial = "T"
			}
			plays := "plays"
			if n == 1 {
				plays = "play"
			}
			strip = append(strip, HistoryStripDay{
				Key:     key,
				Initial: initial,
				Date:    day.Day(),
				Count:   n,
				Today:   back == 0,
				Active:  key == req.day,
				Week:    day.Weekday() == time.Monday && back < historyStripDays-1,
				Title:   fmt.Sprintf("%s — %d %s", dayLabel(day, today), n, plays),
			})
		}
		view.StripStart = today.AddDate(0, 0, -(historyStripDays - 1)).Format("2 Jan")
		for i := range strip {
			if strip[i].Count == 0 {
				strip[i].Height = 2
				continue
			}
			strip[i].Height = max(4, int(math.Sqrt(float64(strip[i].Count)/float64(maxCount))*historyBarHeight+0.5))
		}
		view.Strip = strip
	}
	return view, nil
}

// handleHistoryView re-renders the whole history section for a day filter
// and sort order. The fragment swaps itself in out of band.
func (srv *Server) handleHistoryView(w http.ResponseWriter, r *http.Request) {
	req, err := parseHistoryRequest(r)
	if err != nil || req.cursor != 0 {
		http.Error(w, "invalid history view", http.StatusBadRequest)
		return
	}
	guildID := r.PathValue("guildID")
	gp, ok := srv.requestPlayer(w, guildID)
	if !ok {
		return
	}
	view, err := buildHistoryView(gp, req, time.Now())
	if err != nil {
		http.Error(w, "load history", http.StatusInternalServerError)
		return
	}
	srv.render(w, "panel-history", PanelData{GuildID: guildID, History: view})
}

// handleHistoryPage renders the next page of rows for "Load more".
func (srv *Server) handleHistoryPage(w http.ResponseWriter, r *http.Request) {
	req, err := parseHistoryRequest(r)
	if err != nil || req.cursor == 0 {
		http.Error(w, "invalid history cursor", http.StatusBadRequest)
		return
	}
	guildID := r.PathValue("guildID")
	gp, ok := srv.requestPlayer(w, guildID)
	if !ok {
		return
	}
	view, err := buildHistoryView(gp, req, time.Now())
	if err != nil {
		http.Error(w, "load history", http.StatusInternalServerError)
		return
	}
	srv.render(w, "history-items", PanelData{GuildID: guildID, History: view})
}
