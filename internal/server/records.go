package server

import (
	"net/http"
	"strconv"
	"strings"

	core "github.com/abjelosevic88/pocket-homelab-core/sdk"
	"github.com/abjelosevic88/pocket-homelab-habit-tracker/internal/store"
)

// Listed fields only (docs/records.md in pocket-homelab-core): a reader that
// analyses, such as Pocket Insights, reads the person's habits, trackers and
// the days they marked through GET /api/v1/pocket/records under its own link
// scope, pocket:records. Only the fields listed here leave the app: never
// the journal, the reminder address or the weather.

// records is the route's contract (link scope and manifest offer); the
// server's recordsRoute adds the listing.
var records = &core.Records{Schema: "1"}

// habitRecord is a habit or a tracker as Insights reads it. Habits and
// trackers keep their own ids, so the record id is "h<id>" or "t<id>".
type habitRecord struct {
	ID         string   `json:"id"`
	Type       string   `json:"type"` // habit | tracker
	Name       string   `json:"name"`
	Kind       string   `json:"kind"` // yesno (a habit) | scale | number | yesno
	Unit       string   `json:"unit"`
	Days       []int    `json:"days"`        // ISO weekdays a habit is planned on
	Target     int      `json:"target"`      // a habit's planned days a week
	MinValue   *float64 `json:"min_value"`   // a tracker's range
	MaxValue   *float64 `json:"max_value"`   //
	HigherBest *bool    `json:"higher_best"` // a tracker: is more better?
	StartDate  string   `json:"start_date"`
	EndDate    *string  `json:"end_date"`
	Ended      bool     `json:"ended"`
	CreatedAt  string   `json:"created_at"`
}

// checkinRecord is one marked day: a habit done or missed, or a tracker's value.
type checkinRecord struct {
	ID      string   `json:"id"`       // "h3:2026-11-30"
	HabitID string   `json:"habit_id"` // the habit record's id ("h3", "t2")
	Habit   string   `json:"habit"`    // its name
	Type    string   `json:"type"`     // habit | tracker
	Date    string   `json:"date"`
	Status  string   `json:"status"` // done | missed | value
	Done    *bool    `json:"done"`   // a habit: done (true) or missed (false)
	Value   *float64 `json:"value"`  // a tracker's value
	Unit    string   `json:"unit"`
}

var recordFields = map[string][]string{
	"habit":   {"id", "type", "name", "kind", "unit", "days[]", "target", "min_value", "max_value", "higher_best", "start_date", "end_date", "ended", "created_at"},
	"checkin": {"id", "habit_id", "habit", "type", "date", "status", "done", "value", "unit"},
}

// recordsRoute lists the person's records for the route.
func (s *Server) recordsRoute() *core.Records {
	return &core.Records{
		Schema: records.Schema,
		Meta: func(r *http.Request) (map[string]any, error) {
			return map[string]any{"app": "pocket-habits", "version": Version}, nil
		},
		Kinds: []core.RecordKind{
			{Kind: "habit", Fields: recordFields["habit"], List: s.listHabitRecords},
			{Kind: "checkin", Fields: recordFields["checkin"], List: s.listCheckinRecords},
		},
	}
}

func (s *Server) listHabitRecords(r *http.Request) (map[string]any, error) {
	ctx, uid := r.Context(), me(r)
	habits, err := s.store.ListHabits(ctx, uid, "", true)
	if err != nil {
		return nil, err
	}
	trackers, err := s.store.ListTrackers(ctx, uid, "", true)
	if err != nil {
		return nil, err
	}
	today := store.Today()
	out := map[string]any{}
	for _, h := range habits {
		days := []int{}
		for wd := 1; wd <= 7; wd++ {
			if strings.ContainsRune(h.Days, rune('0'+wd)) {
				days = append(days, wd)
			}
		}
		id := "h" + strconv.FormatInt(h.ID, 10)
		out[id] = habitRecord{ID: id, Type: "habit", Name: h.Name, Kind: "yesno", Days: days, Target: len(days),
			StartDate: h.StartDate, EndDate: h.EndDate, Ended: h.EndDate != nil && *h.EndDate < today, CreatedAt: h.CreatedAt}
	}
	for _, t := range trackers {
		id := "t" + strconv.FormatInt(t.ID, 10)
		minV, maxV, hb := t.MinValue, t.MaxValue, t.HigherIsBetter
		out[id] = habitRecord{ID: id, Type: "tracker", Name: t.Name, Kind: t.Kind, Unit: t.Unit, Days: []int{},
			MinValue: &minV, MaxValue: &maxV, HigherBest: &hb,
			StartDate: t.StartDate, EndDate: t.EndDate, Ended: t.EndDate != nil && *t.EndDate < today, CreatedAt: t.CreatedAt}
	}
	return out, nil
}

func (s *Server) listCheckinRecords(r *http.Request) (map[string]any, error) {
	ctx, uid := r.Context(), me(r)
	habits, err := s.store.ListHabits(ctx, uid, "", true)
	if err != nil {
		return nil, err
	}
	trackers, err := s.store.ListTrackers(ctx, uid, "", true)
	if err != nil {
		return nil, err
	}
	he, err := s.store.HabitEntries(ctx, uid, "0000-01-01", "9999-12-31")
	if err != nil {
		return nil, err
	}
	te, err := s.store.TrackerEntries(ctx, uid, "0000-01-01", "9999-12-31")
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	for _, h := range habits {
		hid := "h" + strconv.FormatInt(h.ID, 10)
		for d, st := range he[h.ID] {
			if st == 0 {
				continue
			}
			done := st > 0
			status := "missed"
			if done {
				status = "done"
			}
			out[hid+":"+d] = checkinRecord{ID: hid + ":" + d, HabitID: hid, Habit: h.Name, Type: "habit", Date: d, Status: status, Done: &done}
		}
	}
	for _, t := range trackers {
		tid := "t" + strconv.FormatInt(t.ID, 10)
		for d, v := range te[t.ID] {
			v := v
			out[tid+":"+d] = checkinRecord{ID: tid + ":" + d, HabitID: tid, Habit: t.Name, Type: "tracker", Date: d, Status: "value", Value: &v, Unit: t.Unit}
		}
	}
	return out, nil
}
