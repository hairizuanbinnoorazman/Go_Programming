package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type memoryStore struct{ tables map[string]map[string]Row }

func newMemory() *memoryStore { return &memoryStore{map[string]map[string]Row{}} }
func (m *memoryStore) Get(_ context.Context, t, k string) (Row, error) {
	if r, ok := m.tables[t][k]; ok {
		return clone(r), nil
	}
	return nil, errMissing
}
func (m *memoryStore) List(_ context.Context, t string) ([]Row, error) {
	rs := []Row{}
	for _, r := range m.tables[t] {
		rs = append(rs, clone(r))
	}
	return rs, nil
}
func (m *memoryStore) Put(_ context.Context, t, k string, r Row, insertOnly bool) error {
	if m.tables[t] == nil {
		m.tables[t] = map[string]Row{}
	}
	old, ok := m.tables[t][k]
	if ok && insertOnly {
		return nil
	}
	r = clone(r)
	if ok && (t == "leads" || t == "outlets") {
		r["first_seen"] = old["first_seen"]
	}
	m.tables[t][k] = r
	return nil
}
func (m *memoryStore) Close() error { return nil }
func TestFeeds(t *testing.T) {
	for _, body := range []string{
		`<rss><channel><item><title>New ramen restaurant opens</title><link>https://EXAMPLE.com/ramen?utm_source=x&amp;a=1#x</link><pubDate>Wed, 23 Dec 2026 04:30:06 +0000</pubDate></item><item><title>Streaming apps</title><link>https://example.com/ads</link></item></channel></rss>`,
		`<feed xmlns="http://www.w3.org/2005/Atom"><entry><title>New ramen restaurant opens</title><link rel="self" href="https://example.com/wrong"/><link rel="alternate" href="https://example.com/ramen?a=1"/><published>2026-12-23T04:30:06Z</published></entry></feed>`,
	} {
		rows, e := parseFeed([]byte(body), Feed{Name: "Test", City: "Singapore"})
		if e != nil || len(rows) != 1 {
			t.Fatalf("%v %v", rows, e)
		}
		r := rows[0]
		if r["url"] != "https://example.com/ramen?a=1" || r["signal"] != "Opening or launch mentioned" || r["published"] != "2026-12-23T04:30:06Z" {
			t.Fatal(r)
		}
	}
}
func TestUnsafeLinks(t *testing.T) {
	for _, u := range []string{"javascript:alert(1)", "https://user:pass@example.com", "file:///tmp/a", "https:///a"} {
		if _, e := safeURL(u); e == nil {
			t.Fatal(u)
		}
	}
}
func TestConditionalCacheAndChunking(t *testing.T) {
	ctx := context.Background()
	m := newMemory()
	calls := 0
	b := bytes.Repeat([]byte("x"), chunkSize*3+1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.Header().Set("ETag", "v1")
			_, _ = w.Write(b)
			return
		}
		if r.Header.Get("If-None-Match") != "v1" {
			t.Error("missing conditional header")
		}
		w.WriteHeader(304)
	}))
	defer server.Close()
	f := newFetcher(m, 24)
	for range 2 {
		got, _, _, e := f.cached(ctx, server.URL)
		if e != nil || !bytes.Equal(got, b) {
			t.Fatal(e)
		}
	}
	if calls != 1 {
		t.Fatal(calls)
	}
	f.hours = 0
	got, _, _, e := f.cached(ctx, server.URL)
	if e != nil || !bytes.Equal(got, b) || calls != 2 {
		t.Fatal(e, calls)
	}
	chunks, _ := m.List(ctx, "cache_chunks")
	for _, r := range chunks {
		v, _ := json.Marshal(r)
		if len(v) > 600_000 {
			t.Fatal("chunk exceeds document budget")
		}
	}
}
func TestEvidenceScopeAndAtomicValidation(t *testing.T) {
	ctx := context.Background()
	m := newMemory()
	r := Row{"name": "DIN", "branch": "KLCC", "city": "Kuala Lumpur", "kind": "operator_statement", "claim": "Non-pork", "url": "https://example.com/", "checked": now()}
	p := filepath.Join(t.TempDir(), "e.json")
	b, _ := json.Marshal([]Row{r})
	_ = os.WriteFile(p, b, 0600)
	for range 2 {
		if e := importEvidence(ctx, m, p); e != nil {
			t.Fatal(e)
		}
	}
	rs, _ := m.List(ctx, "evidence")
	if len(rs) != 1 || rs[0]["branch"] != "KLCC" || rs[0]["kind"] != "operator_statement" {
		t.Fatal(rs)
	}
	bad := clone(r)
	bad["kind"] = "certified"
	b, _ = json.Marshal([]Row{r, bad})
	_ = os.WriteFile(p, b, 0600)
	if e := importEvidence(ctx, m, p); e == nil {
		t.Fatal("invalid evidence accepted")
	}
}
func TestSeasonalAndChains(t *testing.T) {
	for _, n := range []string{"4FINGERS CRISPY CHICKEN", "Kentucky Fried Chicken Management Pte Ltd (KFC)", "JINJJA CHICKEN"} {
		if !fastFood.MatchString(n) {
			t.Fatal(n)
		}
	}
	if fastFood.MatchString("WOKE RAMEN") {
		t.Fatal("ramen excluded")
	}
	r := Row{"chain": "Test", "item": "Seasonal meal", "city": "Singapore", "market": "Singapore", "reason": "Limited-time product announcement", "url": "https://example.com/product", "checked": now(), "evidence": "operator_announcement"}
	at := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	tests := []struct{ start, end, want string }{{"", "2001-01-01", ""}, {"", "", "Availability needs checking"}, {"2026-12-24", "2027-01-01", "Upcoming"}, {"2026-12-23", "2026-12-23", "Within announced dates"}}
	for _, tc := range tests {
		c := clone(r)
		c["start"] = tc.start
		c["end"] = tc.end
		rows, e := seasonalRecords([]Row{c}, at)
		if e != nil {
			t.Fatal(e)
		}
		if tc.want == "" {
			if len(rows) != 0 {
				t.Fatal(rows)
			}
		} else if len(rows) != 1 || rows[0]["availability"] != tc.want {
			t.Fatal(rows)
		}
	}
}
func TestMUISSessionAndPartial(t *testing.T) {
	ctx := context.Background()
	m := newMemory()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/form" {
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "test"})
			fmt.Fprint(w, `<input value='abc' name='__RequestVerificationToken'>`)
			return
		}
		if c, e := r.Cookie("session"); e != nil || c.Value != "test" || r.Header.Get("X-CSRF-TOKEN") != "abc" {
			t.Error("lost MUIS session or token")
		}
		fmt.Fprint(w, `{"data":[{"name":"WOKE RAMEN","address":"A","number":"1"}],"totalRecords":2}`)
	}))
	defer server.Close()
	f := newFetcher(m, 24)
	f.directory = server.URL + "/form"
	f.api = server.URL + "/api"
	n, total, _, e := f.muis(ctx, "ramen")
	if e != nil || n != 1 || total != 2 {
		t.Fatal(n, total, e)
	}
	server.Close()
	n, _, _, e = f.muis(ctx, "ramen")
	if e != nil || n != 1 {
		t.Fatal("cache failed", e)
	}
}
func TestSeedDashboardAndImports(t *testing.T) {
	ctx := context.Background()
	m := newMemory()
	for range 2 {
		if e := importSeed(ctx, m, "seed.json"); e != nil {
			t.Fatal(e)
		}
	}
	for table, want := range map[string]int{"leads": 22, "outlets": 204, "evidence": 1, "health": 7, "cache": 6} {
		rs, _ := m.List(ctx, table)
		if len(rs) != want {
			t.Fatal(table, len(rs))
		}
	}
	if e := importEvidence(ctx, m, "evidence.json"); e != nil {
		t.Fatal(e)
	}
	rs, _ := m.List(ctx, "evidence")
	if len(rs) != 1 {
		t.Fatal("migrated evidence duplicated")
	}
	data, e := collect(ctx, m, ".")
	if e != nil {
		t.Fatal(e)
	}
	if len(data["restaurants"].([]Row)) != 100 {
		t.Fatal("restaurant count", len(data["restaurants"].([]Row)))
	}
	for _, row := range data["restaurants"].([]Row) {
		if str(row, "outlet_key") == "" && !publicCuratedRestaurant(row) {
			t.Fatal("Unreviewed shortlist or evidence entered active restaurants", row)
		}
	}
	data["injection"] = "</script><script>alert(1)</script>"
	b, e := dashboard(data, ".")
	if e != nil || strings.Contains(string(b), "</script><script>") {
		t.Fatal("unsafe dashboard", e)
	}
	out := t.TempDir()
	if e = render(ctx, m, ".", out); e != nil {
		t.Fatal(e)
	}
	h := handler(m, ".")
	for _, path := range []string{"/", "/digest.json", "/health", "/events.ics"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 200 {
			t.Fatal(path, w.Code)
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("POST", "/refresh", nil))
	if w.Code == 200 {
		t.Fatal("mutation endpoint exposed")
	}
}
func TestFirestoreIntegration(t *testing.T) {
	if os.Getenv("FIRESTORE_EMULATOR_HOST") == "" {
		t.Skip("requires Firestore emulator")
	}
	t.Setenv("GOOGLE_CLOUD_PROJECT", "food-discovery-test")
	t.Setenv("FIRESTORE_DATABASE", "(default)")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	s, e := newStore(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	s.prefix = "test_" + fmt.Sprint(time.Now().UnixNano()) + "_"
	if e = importSeed(ctx, s, "seed.json"); e != nil {
		t.Fatal(e)
	}
	if e = importSeed(ctx, s, "seed.json"); e != nil {
		t.Fatal(e)
	}
	data, e := collect(ctx, s, ".")
	if e != nil || len(data["outlets"].([]Row)) != 204 {
		t.Fatal(e)
	}
	old, _ := s.Get(ctx, "leads", str(data["leads"].([]Row)[0], "url"))
	next := clone(old)
	next["first_seen"] = "later"
	next["last_seen"] = now()
	if e = s.Put(ctx, "leads", str(old, "url"), next, false); e != nil {
		t.Fatal(e)
	}
	saved, _ := s.Get(ctx, "leads", str(old, "url"))
	if saved["first_seen"] != old["first_seen"] {
		t.Fatal("first seen lost")
	}
	if e = importEvidence(ctx, s, "evidence.json"); e != nil {
		t.Fatal(e)
	}
	rs, _ := s.List(ctx, "evidence")
	if len(rs) != 1 {
		t.Fatal("duplicate evidence")
	}
	cached, _ := s.List(ctx, "cache")
	for _, r := range cached {
		b, e := cacheBody(ctx, s, r)
		if e != nil || len(b) == 0 {
			t.Fatal(e)
		}
	}
	release, e := s.acquireLease(ctx)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.acquireLease(ctx); e == nil {
		t.Fatal("overlapping lease allowed")
	}
	release()
	release, e = s.acquireLease(ctx)
	if e != nil {
		t.Fatal(e)
	}
	release()
}
