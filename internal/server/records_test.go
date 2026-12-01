package server

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	core "github.com/abjelosevic88/pocket-homelab-core/sdk"
	"github.com/abjelosevic88/pocket-homelab-habit-tracker/internal/config"
	"github.com/abjelosevic88/pocket-homelab-habit-tracker/internal/store"
)

// The listed-fields route (records.go): Pocket Insights reads a person's
// habits, trackers and marked days through pocket:records, and nothing else.
func TestRecordsContract(t *testing.T) {
	fc := newFakeCore(t)
	dir := t.TempDir()
	cfg := &config.Config{AuthMode: "local", SessionTTL: time.Hour, DataDir: dir, DBPath: dir + "/t.db", CoreURL: fc.URL}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	st, err := store.Open(cfg.DBPath, log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	srv := New(cfg, st, log, nil)
	if err := srv.core.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Router())
	t.Cleanup(ts.Close)
	ctx := context.Background()
	a := &store.User{Email: "a@example.com", Name: "A", Role: "admin", PasswordHash: "x"}
	b := &store.User{Email: "b@example.com", Name: "B", Role: "member", PasswordHash: "x"}
	for _, u := range []*store.User{a, b} {
		if err := st.CreateUser(ctx, u); err != nil {
			t.Fatal(err)
		}
		if err := srv.setupUser(ctx, u); err != nil {
			t.Fatal(err)
		}
	}
	fc.links["pcx_a_records"] = [3]string{"a@example.com", "a", core.ScopeRecords}
	fc.links["pcx_a_export"] = [3]string{"a@example.com", "a", core.ScopeMoveExport}
	fc.links["pcx_a_read"] = [3]string{"a@example.com", "a", "habits:read"}

	// A: a habit planned Mon/Wed/Fri, one that ended, a tracker with a unit,
	// marked days of each, a journal line and a reminder address (private)
	end := "2026-11-20"
	walk := &store.Habit{Name: "Morning walk", Color: "#2f9e44", Days: "135", StartDate: "2026-11-01"}
	read := &store.Habit{Name: "Read 20 pages", Days: "1234567", StartDate: "2026-11-01", EndDate: &end}
	for _, h := range []*store.Habit{walk, read} {
		if err := st.CreateHabit(ctx, a.ID, h); err != nil {
			t.Fatal(err)
		}
	}
	water := &store.Tracker{Name: "Water", Kind: "number", MinValue: 0, MaxValue: 4, Step: 0.25, Unit: "l", HigherIsBetter: true, StartDate: "2026-11-01"}
	if err := st.CreateTracker(ctx, a.ID, water); err != nil {
		t.Fatal(err)
	}
	for _, e := range []struct {
		id     int64
		date   string
		status int
	}{{walk.ID, "2026-11-02", 1}, {walk.ID, "2026-11-04", -1}, {walk.ID, "2026-11-06", 1}, {read.ID, "2026-11-03", 1}} {
		if err := st.SetHabitEntry(ctx, a.ID, e.id, e.date, e.status); err != nil {
			t.Fatal(err)
		}
	}
	for d, v := range map[string]float64{"2026-11-02": 1.75, "2026-11-03": 2.5} {
		v := v
		if err := st.SetTrackerEntry(ctx, a.ID, water.ID, d, &v); err != nil {
			t.Fatal(err)
		}
	}
	const secret = "SECRET-JOURNAL-LINE"
	if err := st.SetJournal(ctx, a.ID, "2026-11-02", secret+" a good day", nil); err != nil {
		t.Fatal(err)
	}
	set, _ := st.GetSettings(ctx, a.ID)
	set.ReminderURL = "https://ntfy.example.com/SECRET-TOPIC"
	if err := st.SaveSettings(ctx, a.ID, set); err != nil {
		t.Fatal(err)
	}
	// B's own habit and day, never in A's answer
	bh := &store.Habit{Name: "Bob's stretching", StartDate: "2026-11-01"}
	if err := st.CreateHabit(ctx, b.ID, bh); err != nil {
		t.Fatal(err)
	}
	if err := st.SetHabitEntry(ctx, b.ID, bh.ID, "2026-11-02", 1); err != nil {
		t.Fatal(err)
	}

	link := func(tok string) *client { return &client{t: t, base: ts.URL, hc: http.DefaultClient, tok: tok} }
	code, body := link("pcx_a_records").do("GET", core.RecordsPath, "")
	if code != 200 {
		t.Fatalf("records → %d %s", code, body)
	}
	if os.Getenv("HABITS_RECORDS_FIXTURE") != "" {
		if err := os.WriteFile(os.Getenv("HABITS_RECORDS_FIXTURE"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var ans core.RecordList
	if err := json.Unmarshal([]byte(body), &ans); err != nil {
		t.Fatal(err)
	}
	if ans.Format != "pocket-records/1" || !ans.Filtered || !ans.Full || ans.Meta["schema_version"] != "1" || ans.Meta["app"] != "pocket-habits" {
		t.Fatalf("answer %s", body)
	}
	// every listed field is present in at least one record, and nothing else is
	present := map[string]map[string]bool{}
	byID := map[string]map[string]any{}
	for _, c := range ans.Changes {
		if present[c.Kind] == nil {
			present[c.Kind] = map[string]bool{}
		}
		for _, p := range core.RecordPaths(c.Record) {
			present[c.Kind][p] = true
		}
		byID[c.Kind+"/"+c.ID] = c.Record.(map[string]any)
	}
	for kind, fields := range srv.recordsRoute().Contract() {
		for _, f := range fields {
			if !present[kind][f] {
				t.Errorf("%s: listed field %s is in no record", kind, f)
			}
		}
		allowed := map[string]bool{}
		for _, f := range fields {
			allowed[f] = true
		}
		for p := range present[kind] {
			if !allowed[p] {
				t.Errorf("%s: unlisted field %s sent", kind, p)
			}
		}
	}
	for _, private := range []string{secret, "SECRET-TOPIC", "Bob's stretching", "#2f9e44"} {
		if strings.Contains(body, private) {
			t.Errorf("the answer holds %q: %s", private, body)
		}
	}
	// a few exact values
	h := byID["habit/h"+itoa(walk.ID)]
	if h["name"] != "Morning walk" || h["target"] != float64(3) || h["type"] != "habit" || h["ended"] != false {
		t.Errorf("habit %v", h)
	}
	if r := byID["habit/h"+itoa(read.ID)]; r["end_date"] != "2026-11-20" || r["ended"] != true {
		t.Errorf("ended habit %v", r)
	}
	if c := byID["checkin/h"+itoa(walk.ID)+":2026-11-04"]; c["status"] != "missed" || c["done"] != false || c["habit"] != "Morning walk" {
		t.Errorf("missed day %v", c)
	}
	if c := byID["checkin/t"+itoa(water.ID)+":2026-11-03"]; c["value"] != 2.5 || c["unit"] != "l" || c["status"] != "value" {
		t.Errorf("tracker day %v", c)
	}
	if n := len(ans.Changes); n != 3+3+4+2 { // 2 habits + 3 default trackers + Water, 4 habit days, 2 tracker days
		t.Errorf("%d records", n)
	}

	// link scopes: pocket:records reaches the route and nothing else
	for _, c := range []struct {
		tok, method, path string
		want              int
	}{
		{"pcx_a_records", "GET", "/api/v1/export.json", 403},
		{"pcx_a_records", "GET", "/api/v1/export.csv", 403},
		{"pcx_a_records", "GET", core.PortablePath, 403},
		{"pcx_a_records", "GET", "/api/v1/habits", 403},
		{"pcx_a_records", "GET", "/api/v1/journal", 403},
		{"pcx_a_records", "GET", "/api/v1/settings", 403},
		{"pcx_a_export", "GET", core.RecordsPath, 403},
		{"pcx_a_read", "GET", core.RecordsPath, 403},
		{"pcx_a_export", "GET", "/api/v1/export.json", 200},
	} {
		if code, out := link(c.tok).do(c.method, c.path, ""); code != c.want {
			t.Errorf("%s %s %s → %d, want %d (%s)", c.tok, c.method, c.path, code, c.want, out)
		}
	}
	// the manifest offers the scope
	found := false
	for _, o := range srv.manifest().Offers {
		found = found || o.Scope == core.ScopeRecords
	}
	if !found {
		t.Error("the manifest does not offer pocket:records")
	}
}
