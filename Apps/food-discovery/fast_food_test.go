package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFastFoodMarketAndSourceConsolidation(t *testing.T) {
	sources := []FastFoodSource{{ID: "mcdonalds", Name: "McDonald's", Aliases: []string{"McDonald"}, Market: "Singapore", Cities: []string{"Singapore"}}, {ID: "mcdonalds", Name: "McDonald's", Market: "Malaysia", Cities: []string{"Johor Bahru"}}}
	outlets := []Row{{"name": "MCDONALD’S SINGAPORE", "city": "Singapore", "address": "A"}, {"name": "McDonald", "city": "Singapore", "address": " a "}, {"name": "McDonald", "city": "Singapore", "address": "B"}, {"name": "McDonaldson Cafe", "city": "Singapore", "address": "C"}}
	rows := fastFoodRecords(sources, outlets, nil, []Row{{"title": "McDonald’s new maple burger", "city": "Singapore", "url": "https://example.com/maple"}, {"title": "McDonald's new maple burger", "city": "Singapore", "url": "https://example.com/maple?utm_source=duplicate"}})
	if len(rows) != 2 || len(asRows(rows[0]["outlets"])) != 2 || len(asRows(rows[1]["outlets"])) != 0 {
		t.Fatal(rows)
	}
	if len(asRows(rows[0]["announcements"])) != 1 || len(asRows(rows[1]["announcements"])) != 0 {
		t.Fatal(rows)
	}
	seasonal := []Row{}
	for _, source := range []string{"https://publisher.example/one", "https://operator.example/two", "https://publisher.example/one"} {
		seasonal = append(seasonal, Row{"chain": "McDonald's", "market": "Singapore", "city": "Singapore", "item": "Maple Burger", "url": source})
	}
	seasonal = append(seasonal, Row{"chain": "McDonald’s", "market": "Singapore", "city": "Singapore", "item": "Chicken Burger", "url": "https://example.com/chicken"}, Row{"chain": "McDonald's", "market": "Malaysia", "city": "Johor Bahru", "item": "Maple Burger", "url": "https://example.com/my"}, Row{"chain": "McDonald's", "market": "Malaysia", "city": "Penang", "item": "Maple Burger", "url": "https://example.com/my"})
	groups := groupSeasonal(seasonal)
	if len(groups) != 2 || len(asRows(groups[0]["items"])) != 2 || len(asRows(asRows(groups[0]["items"])[0]["references"])) != 2 || len(groups[1]["cities"].([]string)) != 2 {
		t.Fatal(groups)
	}
}

func TestChainMenusPreserveBranchPricesWithoutDuplicateCards(t *testing.T) {
	chains := []Row{{"name": "Pizza Hut", "outlets": []Row{{"name": "Pizza Hut", "outlet_key": "one"}, {"name": "Pizza Hut", "outlet_key": "two"}}}, {"name": "Malaysia chain", "outlets": []Row{}}}
	menus := []Row{{"outlet_keys": []string{"one"}, "items": []Row{{"name": "Mushroom Pizza", "price": "$15", "currency": "SGD", "url": "https://example.com/one"}}}, {"outlet_keys": []string{"two"}, "items": []Row{{"name": "Mushroom Pizza", "price": "$17", "currency": "SGD", "url": "https://example.com/two"}}}}
	attachChainMenus(chains, menus)
	items := asRows(chains[0]["menu_items"])
	if len(items) != 1 || len(asRows(items[0]["price_options"])) != 2 || chains[0]["menu_outlet_count"] != 2 {
		t.Fatal(chains)
	}
	if chains[1]["menu_outlet_count"] != 0 {
		t.Fatal("cross-market menu leakage")
	}
}

func TestChainOutletRetainsBrandMenuMatch(t *testing.T) {
	sources := []FastFoodSource{{ID: "mcdonalds", Name: "McDonald's", Market: "Malaysia", Cities: []string{"Johor Bahru"}}}
	outlets := []Row{{"key": "branch", "name": "McDonald's New Branch", "brand": "McDonalds Malaysia", "city": "Johor Bahru", "address": "1 Public Street"}}
	menus := []Row{{"id": "national", "brands": []string{"McDonalds Malaysia"}, "cities": []string{"Johor Bahru"}, "scope": "shared", "items": []Row{{"name": "Chicken Burger", "price": "RM 10", "currency": "MYR"}}}}
	chains := fastFoodRecords(sources, outlets, nil, nil)
	attachChainMenus(chains, menus)
	branches := rowSlice(chains[0]["outlets"])
	if len(branches) != 1 || branches[0]["menu_item_count"] != 1 || chains[0]["menu_outlet_count"] != 1 {
		t.Fatal(chains)
	}
}

func TestFastFoodAnnouncementReviewLeads(t *testing.T) {
	body := `<a href="/maple?utm_source=mail"><img alt="New Maple BBQ Burger"></a><a href="/maple">New Maple BBQ Burger</a><a href="https://other.example/new">New festive chicken</a><a href="javascript:alert(1)">New Chicken</a><a href="/jobs">New careers</a><a href="/regular">Chicken Burger</a>`
	rows, e := fastFoodAnnouncements([]byte(body), "https://example.com/")
	if e != nil || len(rows) != 1 || rows[0]["url"] != "https://example.com/maple" {
		t.Fatal(rows, e)
	}
	if _, e = fastFoodAnnouncements([]byte(`<title>Just a moment...</title>`), "https://example.com/"); e == nil {
		t.Fatal("access challenge accepted as content")
	}
}

func TestFastFoodRefreshRetainsLeadsAndHonorsRobots(t *testing.T) {
	fail := false
	privateCalls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			fmt.Fprint(w, "User-agent: *\nDisallow: /private\n")
		case "/private":
			privateCalls++
			t.Error("disallowed page fetched")
		default:
			if fail {
				w.WriteHeader(503)
			} else {
				fmt.Fprint(w, `<a href="/new">New festive chicken burger</a>`)
			}
		}
	}))
	defer srv.Close()
	root := t.TempDir()
	b, _ := json.Marshal([]FastFoodSource{{ID: "test", Name: "Test", Market: "Singapore", Cities: []string{"Singapore"}, URL: srv.URL}, {ID: "private", Name: "Private", Market: "Singapore", Cities: []string{"Singapore"}, URL: srv.URL + "/private"}})
	if e := os.WriteFile(filepath.Join(root, "fast-food-sources.json"), b, 0600); e != nil {
		t.Fatal(e)
	}
	m := newMemory()
	ctx := context.Background()
	if e := refreshFastFood(ctx, m, root, 0); e != nil {
		t.Fatal(e)
	}
	row, _ := m.Get(ctx, "health", "Fast food · test · Singapore")
	if len(asRows(row["announcements"])) != 1 {
		t.Fatal(row)
	}
	fail = true
	if e := refreshFastFood(ctx, m, root, 0); e != nil {
		t.Fatal(e)
	}
	row, _ = m.Get(ctx, "health", "Fast food · test · Singapore")
	if row["status"] != "ERROR" || len(asRows(row["announcements"])) != 1 || privateCalls != 0 {
		t.Fatal(row, privateCalls)
	}
}

func TestJohorBahruEvidence(t *testing.T) {
	r := Row{"name": "Test", "branch": "A", "city": "Johor Bahru", "kind": "operator_statement", "claim": "Test claim", "url": "https://example.com/", "checked": now()}
	if e := validateEvidence(r); e != nil {
		t.Fatal(e)
	}
	r["city"] = "Unknown"
	if validateEvidence(r) == nil {
		t.Fatal("unknown city accepted")
	}
}

func TestFastFoodSnapshotDashboard(t *testing.T) {
	ctx := context.Background()
	m := newMemory()
	if e := importSeed(ctx, m, "seed.json"); e != nil {
		t.Fatal(e)
	}
	if path := os.Getenv("FOOD_SOURCE_REPORT"); path != "" {
		rows, e := readRows(path)
		if e != nil {
			t.Fatal(e)
		}
		for _, row := range rows {
			if e = m.Put(ctx, "health", str(row, "source"), row, false); e != nil {
				t.Fatal(e)
			}
		}
	}
	data, e := collect(ctx, m, ".")
	if e != nil {
		t.Fatal(e)
	}
	seen := map[string]bool{}
	for _, row := range asRows(data["fast_food"]) {
		key := str(row, "chain_id") + "|" + str(row, "market")
		if seen[key] {
			t.Fatal("duplicate chain market", key)
		}
		seen[key] = true
	}
	if !seen["mcdonalds|Singapore"] || !seen["mcdonalds|Malaysia"] {
		t.Fatal("missing chain markets")
	}
	rows, e := readRows("seasonal.json")
	if e != nil {
		t.Fatal(e)
	}
	rows, e = seasonalRecords(rows, time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC))
	if e != nil {
		t.Fatal(e)
	}
	groups := groupSeasonal(rows)
	for _, g := range groups {
		if str(g, "chain_id") == "mcdonalds" && str(g, "market") == "Singapore" {
			items := asRows(g["items"])
			if len(items) != 2 || len(asRows(items[0]["references"])) != 2 {
				t.Fatal("Maple products or references lost", g)
			}
		}
	}
	if dir := os.Getenv("FOOD_SOURCE_PREVIEW"); dir != "" {
		if e = render(ctx, m, ".", dir); e != nil {
			t.Fatal(e)
		}
	}
}

// Optional real website sweep; does not connect to Firestore or deploy anything.
func TestLiveFastFoodSources(t *testing.T) {
	if os.Getenv("FOOD_LIVE_SOURCE_CHECK") != "1" {
		t.Skip("set FOOD_LIVE_SOURCE_CHECK=1 to check public websites")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	m := newMemory()
	if e := refreshFastFood(ctx, m, ".", 0); e != nil {
		t.Fatal(e)
	}
	rows, _ := m.List(ctx, "health")
	for _, r := range rows {
		t.Log(r["source"], r["status"], r["detail"])
	}
	if path := os.Getenv("FOOD_SOURCE_REPORT"); path != "" {
		b, e := json.MarshalIndent(rows, "", "  ")
		if e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(path, b, 0600); e != nil {
			t.Fatal(e)
		}
	}
}
