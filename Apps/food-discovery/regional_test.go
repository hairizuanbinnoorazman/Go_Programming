package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRegionalGeographicBoundaries(t *testing.T) {
	for _, v := range []struct {
		city, address string
		lat, lon      float64
		want          bool
	}{
		{"Johor Bahru", "80000 Johor Bharu Johor", 1.46, 103.76, true}, {"Johor Bahru", "81300 Skudai Johor", 1.53, 103.66, true}, {"Johor Bahru", "81000 Kulai Johor", 1.65, 103.60, false}, {"Kuala Lumpur", "50088 Kuala Lumpur", 3.158, 101.712, true}, {"Kuala Lumpur", "Petaling Jaya Selangor", 3.13, 101.64, false}, {"Kuala Lumpur", "IOI City Mall Putrajaya", 2.97, 101.71, false}, {"Penang", "14000 Bukit Mertajam Pulau Pinang", 5.36, 100.46, true}, {"Penang", "Kulim Kedah", 5.36, 100.56, false},
	} {
		if got := regionalGeo(v.city, v.address, v.lat, v.lon); got != v.want {
			t.Errorf("%+v: %v", v, got)
		}
	}
}
func TestRatingsStayWithOutletAndMarket(t *testing.T) {
	rows := []Row{{"name": "Same Chain", "city": "Singapore", "outlet_key": "sg-a"}, {"name": "Same Chain", "city": "Singapore", "outlet_key": "sg-b"}, {"name": "Same Chain", "city": "Penang", "outlet_key": "pg"}}
	r := Row{"id": "rating-a", "platform": "Google", "reported_by": "Public directory", "rating": 4.5, "best_rating": 5, "review_count": 123, "city": "Singapore", "url": "https://example.com/a", "checked": now(), "outlet_keys": []string{"sg-a", "pg"}}
	attachRatings(rows, []Row{r})
	if len(asRows(rows[0]["ratings"])) != 1 || len(asRows(rows[1]["ratings"])) != 0 || len(asRows(rows[2]["ratings"])) != 0 {
		t.Fatal(rows)
	}
	r["review_count"] = -1
	if validateRating(r) == nil {
		t.Fatal("negative review count accepted")
	}
}
func TestAllLocationCoverageCountsFastFoodOnce(t *testing.T) {
	outlets := []Row{{"key": "sg-a", "name": "Cafe A", "city": "Singapore", "address": "A"}, {"key": "sg-kfc", "name": "KFC", "city": "Singapore", "address": "B"}, {"key": "my-a", "name": "Cafe A", "city": "Penang", "address": "C"}}
	menus := []Row{{"id": "m1", "names": []string{"Cafe A"}, "currency": "SGD", "items": []Row{{"name": "Chicken Rice", "currency": "SGD"}}}, {"id": "m2", "outlet_keys": []string{"sg-kfc"}, "currency": "SGD", "items": []Row{{"name": "Chicken", "currency": "SGD"}}}}
	curated := []Row{{"name": "Cafe A", "city": "Singapore", "address": "A", "outlet_key": "sg-a"}}
	c := allLocationCoverage(outlets, curated, menus, nil)
	if c["total"] != 3 || c["with_menus"] != 2 {
		t.Fatal(c)
	}
	byCity := c["by_city"].(map[string]Row)
	if byCity["Penang"]["with_menus"] != 0 {
		t.Fatal("SG menu leaked to Malaysia", c)
	}
}
func TestCatalogueImportValidatesEverythingBeforeWrites(t *testing.T) {
	s := newMemory()
	ctx := context.Background()
	outlet := Row{"key": "my-a", "name": "Cafe A", "city": "Penang", "address": "1 Road", "source": "https://example.com/a", "last_seen": now(), "first_seen": now()}
	snapshot := CatalogueSnapshot{Outlets: []Row{outlet}, Ratings: []Row{{"id": "rating", "platform": "Google", "rating": 4.5, "best_rating": 5, "review_count": 20, "outlet_keys": []string{"not-known"}, "city": "Penang", "url": "https://example.com/a", "checked": now()}}}
	path := filepath.Join(t.TempDir(), "snapshot.json")
	b, _ := json.Marshal(snapshot)
	os.WriteFile(path, b, 0600)
	if importCatalogue(ctx, s, path) == nil {
		t.Fatal("invalid reference accepted")
	}
	rows, _ := s.List(ctx, "outlets")
	if len(rows) != 0 {
		t.Fatal("partial import occurred", rows)
	}
	snapshot.Ratings[0]["outlet_keys"] = []string{"my-a"}
	b, _ = json.Marshal(snapshot)
	os.WriteFile(path, b, 0600)
	if e := importCatalogue(ctx, s, path); e != nil {
		t.Fatal(e)
	}
	rows, _ = s.List(ctx, "outlets")
	if len(rows) != 1 {
		t.Fatal(rows)
	}
}
func TestRegionalDetailNeverTreatsCuisineTagsAsMenu(t *testing.T) {
	body := []byte(`<script type="application/ld+json">{"@type":"Restaurant","name":"Cafe A","address":{"streetAddress":"1 Road, 10300 George Town, Pulau Pinang"},"geo":{"latitude":5.4,"longitude":100.3},"hasCertification":{"certificationIdentification":"COMP-TEST","expires":"2028-12-31"}}</script><dt title="Menu">Menu</dt><dd>Nasi Kandar (suggested from name)</dd>`)
	r, e := parseRegionalOutlet(body, "https://example.com/a", "Penang", time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC))
	if e != nil || r == nil {
		t.Fatal(r, e)
	}
	if len(asRows(r["menu_items"])) != 0 {
		t.Fatal("cuisine tags counted as menu", r)
	}
}

func TestPublisherRatingsRequireCorrectBranch(t *testing.T) {
	outlets := []Row{{"key": "a", "name": "PastaMania", "city": "Singapore", "address": "930 Yishun Avenue 2 Northpoint Shopping Centre 769098"}, {"key": "b", "name": "PastaMania", "city": "Singapore", "address": "4 Tampines Central 5 Tampines Mall 529510"}}
	body := []byte(`<h2>2. PastaMania — pasta menu</h2><div>Google rating 4.7 (4,292 reviews, Northpoint City). Other outlet: 4 Tampines Central 5 Tampines Mall 529510</div><h2>Other heading</h2>`)
	rows, e := parseMoreBetterRatings(body, "https://example.com/article", outlets)
	if e != nil || len(rows) != 1 || asStrings(rows[0]["outlet_keys"])[0] != "a" {
		t.Fatal(rows, e)
	}
	if ratingAddressMatch("4 Street Jalan Mutiara 14400 Penang", Row{"address": "4 Jalan Mutiara 50000 Kuala Lumpur", "city": "Kuala Lumpur"}) {
		t.Fatal("different postcode accepted")
	}
}

func TestSharedBrandMenusStayWithinCountryAndDeduplicateSources(t *testing.T) {
	menu := Row{"id": "national-my", "brands": []string{"ZUS COFFEE"}, "names": []string{"ZUS COFFEE OLD"}, "currency": "MYR", "items": []Row{{"name": "CEO Latte", "price": "RM10.90", "currency": "MYR"}}}
	rows := []Row{{"name": "ZUS COFFEE NEW BRANCH", "brand": "ZUS COFFEE", "city": "Penang"}, {"name": "ZUS COFFEE OLD", "brand": "ZUS COFFEE", "city": "Penang"}, {"name": "ZUS COFFEE", "brand": "ZUS COFFEE", "city": "Singapore"}}
	attachMenus(rows, []Row{menu})
	if len(asRows(rows[0]["menu_items"])) != 1 || len(asRows(rows[1]["menus"])) != 1 || len(asRows(rows[2]["menu_items"])) != 0 {
		t.Fatal(rows)
	}
}

func TestRegionalDateUsesSingaporeMidnight(t *testing.T) {
	at := time.Date(2026, 12, 23, 16, 0, 0, 0, time.UTC)
	if got := regionalDay(at); got != "2026-12-24" {
		t.Fatal(got)
	}
}

func TestPenangStreetNamedPerakIsInsidePenang(t *testing.T) {
	if !regionalGeo("Penang", "1 Jalan Perak, 10150 George Town, Pulau Pinang", 5.4, 100.31) {
		t.Fatal("Penang street name mistaken for neighbouring state")
	}
	if regionalGeo("Penang", "1 Road, 14000 Border, Perak, Malaysia", 5.1, 100.5) {
		t.Fatal("Neighbouring state's address accepted")
	}
}
