package main

import (
	"context"
	"testing"
)

func TestFoodTripRatingsKeepBranchAndExactCount(t *testing.T) {
	outlets := []Row{{"key": "a", "name": "Cafe Arang", "city": "Penang", "address": "15 Jalan Masjid Kapitan Keling 10200 George Town"}, {"key": "b", "name": "Cafe Arang", "city": "Penang", "address": "23 Jalan Masjid Kapitan Keling 10300 George Town"}}
	body := []byte(`<li id="p-place"><strong>Cafe Arang</strong> · Elite · ★ 4.9 · 1,234 Google reviews · Michelin Guide · 15 Jalan Masjid Kapitan Keling 10200 George Town</li>`)
	rows, e := parseFoodTripRatings(body, "https://example.com/area", "Penang", outlets)
	if e != nil || len(rows) != 1 || asStrings(rows[0]["outlet_keys"])[0] != "a" || rows[0]["review_count"] != 1234 {
		t.Fatal(rows, e)
	}
	if rows[0]["reported_by"] != "FoodTrip" || rows[0]["url"] != "https://example.com/area#p-place" {
		t.Fatal(rows)
	}
	rows, e = parseFoodTripRatings([]byte(`<li id="p-rounded"><strong>Cafe Arang</strong> · ★ 4.9 · 1.2K Google reviews · 15 Jalan Masjid Kapitan Keling 10200 George Town</li>`), "https://example.com/area", "Penang", outlets)
	if e != nil || len(rows) != 0 {
		t.Fatal("rounded count interpreted as exact", rows, e)
	}
}

func TestHHWTRatingsRejectAmbiguousClosedAndMissingCounts(t *testing.T) {
	outlets := []Row{{"key": "a", "name": "Cafe Arang", "city": "Penang", "address": "15 Jalan Masjid Kapitan Keling 10200 George Town"}}
	body := []byte(`<script id="__NEXT_DATA__">{"props":{"pageProps":{"venueCatPage":{"venues":[{"id":12,"name":"Cafe Arang","address":"15 Jalan Masjid Kapitan Keling 10200 George Town","rating_google":"4.7","rating_google_total":668},{"id":13,"name":"Cafe Arang","address":"15 Jalan Masjid Kapitan Keling 10200 George Town","rating_google":"4.8","rating_google_total":2,"is_business_closed":true},{"id":14,"name":"Cafe Arang","address":"15 Jalan Masjid Kapitan Keling 10200 George Town","rating_google":"4.8"}]}}}}</script>`)
	rows, e := parseHHWTRatings(body, "https://example.com/venues", "Penang", outlets)
	if e != nil || len(rows) != 1 || rows[0]["review_count"] != 668 || rows[0]["reported_by"] != "Have Halal Will Travel" {
		t.Fatal(rows, e)
	}
	outlets = append(outlets, clone(outlets[0]))
	rows, e = parseHHWTRatings(body, "https://example.com/venues", "Penang", outlets)
	if e != nil || len(rows) != 0 {
		t.Fatal("ambiguous branch accepted", rows, e)
	}
}

func TestReviewedDuplicateCountsOnceAndRetainsBranchEvidence(t *testing.T) {
	outlets := []Row{{"key": "canonical", "name": "LADAL & CLOVE KITCHEN", "city": "Johor Bahru", "address": "Level 8 PTB19109", "alias_outlet_keys": []string{"old-spelling"}}, {"key": "old-spelling", "name": "LADA & CLOVE RESTAURANT", "city": "Johor Bahru", "address": "Level 8 PTB 19109", "duplicate_of": "canonical"}}
	menus := []Row{{"id": "branch-menu", "outlet_keys": []string{"old-spelling"}, "currency": "MYR", "items": []Row{{"name": "Chicken Rice", "currency": "MYR"}}}}
	ratings := []Row{ratingRow("Publisher", "Google", "https://example.com/rating", 4.5, 123, outlets[1])}
	report := allLocationCoverage(outlets, nil, menus, ratings)
	city := report["by_city"].(map[string]Row)["Johor Bahru"]
	if city["total"] != 1 || city["with_menus"] != 1 || city["with_ratings"] != 1 {
		t.Fatal(city)
	}
	// Nearby separately identified venues still count independently.
	outlets[1]["duplicate_of"] = ""
	report = allLocationCoverage(outlets, nil, menus, ratings)
	if report["total"] != 2 {
		t.Fatal(report)
	}
}

func TestReviewedPremisesExcludedAndReviewMetadataRetained(t *testing.T) {
	previous := Row{"excluded_reason": "Restricted military kitchen", "exclusion_evidence": "https://example.com/source", "identity_review": "Reviewed source description"}
	row := Row{"key": "military", "name": "Military kitchen", "city": "Penang", "address": "Restricted compound"}
	retainOutletReview(row, previous)
	if row["excluded_reason"] != previous["excluded_reason"] || row["exclusion_evidence"] != previous["exclusion_evidence"] {
		t.Fatal(row)
	}
	if report := allLocationCoverage([]Row{row}, nil, nil, nil); report["total"] != 0 {
		t.Fatal(report)
	}
	row["excluded_reason"] = ""
	retainOutletReview(row, previous)
	if row["excluded_reason"] != "" {
		t.Fatal("explicit reviewed update overwritten", row)
	}
}

func TestPendingChainScopesNeedIndependentEligibleBranches(t *testing.T) {
	sources := []FastFoodSource{{ID: "pending", Name: "Pending Chain", Market: "Malaysia", Cities: []string{"Penang"}, ResearchOnly: true}}
	if rows := fastFoodRecords(sources, nil, nil, nil); rows[0]["research_only"] != true {
		t.Fatal(rows)
	}
	outlets := []Row{{"key": "certified", "name": "Pending Chain", "city": "Penang", "address": "Public mall"}}
	if rows := fastFoodRecords(sources, outlets, nil, nil); rows[0]["research_only"] != false {
		t.Fatal("independently eligible branch hidden", rows)
	}
	outlets[0]["excluded_reason"] = "Nonpublic kitchen"
	if rows := fastFoodRecords(sources, outlets, nil, nil); rows[0]["research_only"] != true || len(asRows(rows[0]["outlets"])) != 0 {
		t.Fatal(rows)
	}
}

func TestActiveExportOmitsReviewedNonpublicObservations(t *testing.T) {
	ctx := context.Background()
	s := newMemory()
	for key, reason := range map[string]string{"public": "", "factory": "Factory food operation", "military": "Restricted military premises", "school": "Inaccessible school canteen"} {
		r := Row{"key": key, "name": "Fixture " + key, "address": "1 Fixture Road", "city": "Penang", "source": "https://example.com/" + key, "last_seen": now(), "excluded_reason": reason}
		if e := s.Put(ctx, "outlets", key, r, false); e != nil {
			t.Fatal(e)
		}
	}
	data, e := collect(ctx, s, ".")
	if e != nil {
		t.Fatal(e)
	}
	rows := rowSlice(data["outlets"])
	if len(rows) != 1 || str(rows[0], "key") != "public" {
		t.Fatal("nonpublic observation remains in active export", rows)
	}
	for _, r := range rowSlice(data["restaurants"]) {
		if key := str(r, "outlet_key"); key == "factory" || key == "military" || key == "school" {
			t.Fatal("nonpublic card published", r)
		}
	}
	stored, e := s.List(ctx, "outlets")
	if e != nil || len(stored) != 4 {
		t.Fatal("source observations lost", stored, e)
	}
}

func TestCanteenAccessNeedsEvidenceAndIgnoresAdjacentStreetNames(t *testing.T) {
	row := Row{"city": "Singapore", "name": "Staff Canteen Stall", "establishment_type": "Staff Canteen", "address": "Airport Boulevard"}
	if publicCatalogueOutlet(row) {
		t.Fatal("staff premises accepted without access evidence")
	}
	row["public_access"] = true
	if publicCatalogueOutlet(row) {
		t.Fatal("unsupported public-access flag accepted")
	}
	row["public_access_evidence"] = "https://example.com/airport-public-canteen"
	if !publicCatalogueOutlet(row) {
		t.Fatal("verified public canteen rejected")
	}
	row["excluded_reason"] = "Reviewed restricted access"
	if publicCatalogueOutlet(row) {
		t.Fatal("explicit reviewed exclusion ignored")
	}
	if !publicCatalogueOutlet(Row{"city": "Singapore", "name": "Public Cafe", "address": "1 School Road, beside Military Academy"}) {
		t.Fatal("adjacent institution name mistaken for actual premises")
	}
}

func TestPublicAccessEvidenceDoesNotOverrideSchoolPremises(t *testing.T) {
	for _, label := range []string{"School Canteen", "Student Canteen", "KANTIN SEKOLAH AGAMA EXAMPLE"} {
		row := Row{"name": label, "city": "Singapore", "address": "1 School Road", "public_access": true, "public_access_evidence": "https://venue.example/visit"}
		if publicCatalogueOutlet(row) {
			t.Fatal("School/student premise admitted through access flag", row)
		}
	}
	shop := Row{"name": "Public Cafe", "city": "Singapore", "address": "10 School Road"}
	if !publicCatalogueOutlet(shop) {
		t.Fatal("Nearby school street name excluded a public shop")
	}
	shop["establishment_type"], shop["public_access"], shop["public_access_evidence"] = "School", true, "https://venue.example/visit"
	if publicCatalogueOutlet(shop) {
		t.Fatal("Explicit school premises admitted through an access flag")
	}
}
