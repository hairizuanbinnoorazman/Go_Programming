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

func TestSingaporeSeasonalWatchlistCoverage(t *testing.T) {
	data, err := collect(context.Background(), newMemory(), ".")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, group := range rowSlice(data["seasonal"]) {
		if str(group, "market") != "Singapore" {
			continue
		}
		id := str(group, "chain_id")
		if seen[id] {
			t.Fatal("duplicate seasonal chain", id)
		}
		seen[id] = true
		if str(group, "collection_status") == "" || str(group, "url") == "" {
			t.Fatal("missing collection coverage", group)
		}
	}
	for _, id := range []string{"burger-king", "mcdonalds", "kfc", "pizza-hut", "more-batter", "texas-chicken", "jinjja", "wingstop", "dominos", "popeyes", "jollibee", "crave", "ordinary-burgers", "subway", "stuffd", "epik-kebabs"} {
		if !seen[id] {
			t.Error("missing Singapore seasonal chain", id)
		}
	}
}

func TestSeasonalWatchlistPreservesProductsAndCityScope(t *testing.T) {
	groups := groupSeasonal([]Row{{"chain_id": "test", "chain": "Test", "market": "Malaysia", "city": "Penang", "item": "Limited burger"}})
	chains := []Row{{"chain_id": "test", "name": "Test", "market": "Malaysia", "cities": []string{"Penang", "Johor Bahru"}, "collection_status": "ERROR", "collected": "2026-12-24", "url": "https://example.com"}, {"chain_id": "empty", "name": "Empty", "market": "Singapore", "cities": []string{"Singapore"}, "collection_status": "Not checked yet"}}
	result := seasonalWatchlist(groups, chains)
	if len(result) != 2 || len(rowSlice(result[0]["items"])) != 1 || len(rowSlice(result[1]["items"])) != 0 {
		t.Fatal(result)
	}
	item := rowSlice(result[0]["items"])[0]
	if len(asStrings(item["cities"])) != 1 || asStrings(item["cities"])[0] != "Penang" || len(asStrings(result[0]["cities"])) != 2 || str(result[0], "collection_status") != "ERROR" {
		t.Fatal(result)
	}
}

// Exercise the command used by Cloud Scheduler without AI or external websites:
// discover a fresh chain review link without promoting its headline into a product,
// then retain that review lead when the chain site fails.
func TestDailyDiscoveryRefreshesChainAndSeasonalTogether(t *testing.T) {
	failed := false
	checks := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			fmt.Fprint(w, "User-agent: *\nAllow: /\n")
		case "/":
			checks++
			if failed {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			fmt.Fprint(w, `<a href="/limited">New festive chicken burger</a>`)
		case "/limited":
			fmt.Fprintf(w, `<h1>Test Chain festive chicken burger</h1><article>Limited-time food in Singapore while stocks last.</article><script type="application/ld+json">{"@type":"NewsArticle","datePublished":%q}</script>`, time.Now().Add(-time.Hour).UTC().Format(time.RFC3339))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	root := t.TempDir()
	sources, _ := json.Marshal([]FastFoodSource{{ID: "test", Name: "Test Chain", Market: "Singapore", Cities: []string{"Singapore"}, URL: srv.URL}})
	for name, body := range map[string][]byte{"fast-food-sources.json": sources, "sources.json": []byte(`{"feeds":[],"cache_hours":0}`)} {
		if err := os.WriteFile(filepath.Join(root, name), body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	store := newMemory()
	if err := refreshDiscovery(ctx, store, root); err != nil {
		t.Fatal(err)
	}

	rows, _ := store.List(ctx, "seasonal")
	health, _ := store.Get(ctx, "health", "Fast food · test · Singapore")
	if checks != 1 || len(rows) != 0 || len(rowSlice(health["announcements"])) != 1 {
		t.Fatal(checks, rows, health)
	}
	failed = true
	if err := refreshDiscovery(ctx, store, root); err != nil {
		t.Fatal(err)
	}
	rows, _ = store.List(ctx, "seasonal")
	health, _ = store.Get(ctx, "health", "Fast food · test · Singapore")
	if checks != 2 || len(rows) != 0 || str(health, "status") != "ERROR" || len(rowSlice(health["announcements"])) != 1 {
		t.Fatal(checks, rows, health)
	}
}

func TestFastFoodFallbackAndCoverageGap(t *testing.T) {
	fallbackWorks := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			fmt.Fprint(w, "User-agent: *\nAllow: /\n")
		case "/updates":
			if fallbackWorks {
				fmt.Fprint(w, `<a href="/limited">New festive chicken burger</a>`)
			} else {
				fmt.Fprint(w, `<h1>Our regular menu</h1>`)
			}
		default:
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	defer srv.Close()
	root := t.TempDir()
	sources, _ := json.Marshal([]FastFoodSource{{ID: "test", Name: "Test", Market: "Singapore", Cities: []string{"Singapore"}, URL: srv.URL, UpdatesURLs: []string{srv.URL + "/updates"}}})
	if err := os.WriteFile(filepath.Join(root, "fast-food-sources.json"), sources, 0600); err != nil {
		t.Fatal(err)
	}
	store := newMemory()
	ctx := context.Background()
	if err := refreshFastFood(ctx, store, root, 0); err != nil {
		t.Fatal(err)
	}
	row, _ := store.Get(ctx, "health", "Fast food · test · Singapore")
	if str(row, "status") != "PARTIAL" || len(rowSlice(row["announcements"])) != 1 || len(rowSlice(row["source_checks"])) != 2 {
		t.Fatal(row)
	}
	fallbackWorks = false
	// A successful, empty source is a coverage gap, never proof of no offers.
	sources, _ = json.Marshal([]FastFoodSource{{ID: "empty", Name: "Empty", Market: "Singapore", Cities: []string{"Singapore"}, URL: srv.URL + "/updates"}})
	if err := os.WriteFile(filepath.Join(root, "fast-food-sources.json"), sources, 0600); err != nil {
		t.Fatal(err)
	}
	if err := refreshFastFood(ctx, store, root, 0); err != nil {
		t.Fatal(err)
	}
	row, _ = store.Get(ctx, "health", "Fast food · empty · Singapore")
	if str(row, "status") != "GAP" {
		t.Fatal(row)
	}
}

func TestOperatorFeedSeasonalityAndVisibility(t *testing.T) {
	source := FastFoodSource{ID: "popeyes", Name: "Popeyes", Market: "Singapore", Cities: []string{"Singapore"}}
	at := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	body := []byte(`{"data":[{"_id":42,"seo":"chocolate","title":"Chocolate Hazelnut Sundae","overview":"<p>Christmas limited-time dessert in Singapore.</p>"},{"_id":1,"title":"Regular chicken","overview":"Our permanent favourite"},{"_id":2,"title":"Chicken vouchers","overview":"Festive coupons"},{"_id":3,"title":"Future festive chicken","overview":"Limited time","minD":2000000000},{"_id":4,"title":"Old festive chicken","overview":"Limited time","maxD":1000000000}]}`)
	rows, err := popeyesSeasonalFeed(body, source, at)
	if err != nil || len(rows) != 1 || str(rows[0], "evidence") != "operator_announcement" || str(rows[0], "start") != "" || str(rows[0], "end") != "" {
		t.Fatal(rows, err)
	}
	if _, err := popeyesSeasonalFeed([]byte(`<script>not JSON</script>`), source, at); err == nil {
		t.Fatal("script accepted as JSON")
	}
}

func TestDynamicProductDiscoveryAndRetirement(t *testing.T) {
	source := FastFoodSource{ID: "epik-kebabs", Name: "EPIKebabs", Market: "Singapore", Cities: []string{"Singapore"}, ProductPage: "https://epikebabs.getz.co/Category/limited-time-menu.html"}
	page := func(name string) []byte {
		return []byte(`<section id="category-section"><h2>Limited Time Menu</h2><div class="item-products"><div class="product__title">` + name + `</div><div class="description">Current seasonal creation</div></div></section>`)
	}
	at := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	first, err := seasonalProductPage(page("Mango Kebab Wrap"), source, at)
	if err != nil || len(first) != 1 {
		t.Fatal(first, err)
	}
	writes := map[string]Row{}
	applySeasonalSnapshot(writes, "listing", first, at)
	next, err := seasonalProductPage(page("Curry Chicken Wrap"), source, at.Add(time.Hour))
	if err != nil || len(next) != 1 || str(next[0], "item") == str(first[0], "item") {
		t.Fatal(next, err)
	}
	applySeasonalSnapshot(writes, "listing", next, at.Add(time.Hour))
	if writes[seasonalKey(first[0])]["inactive"] != true || writes[seasonalKey(next[0])]["inactive"] != false {
		t.Fatal(writes)
	}
	// A failure preserves the current observation and reports it as stale.
	markSeasonalSourceFailure(writes, "listing")
	current := writes[seasonalKey(next[0])]
	if current["inactive"] == true || str(current, "source_status") != "ERROR" {
		t.Fatal(current)
	}
	// A structurally valid empty category means the product has disappeared.
	empty, err := seasonalProductPage([]byte(`<section id="category-section"><h2>Limited Time Menu</h2></section>`), source, at)
	if err != nil || len(empty) != 0 {
		t.Fatal(empty, err)
	}
	applySeasonalSnapshot(writes, "listing", empty, at.Add(2*time.Hour))
	if writes[seasonalKey(next[0])]["inactive"] != true {
		t.Fatal(writes)
	}
	if _, err := seasonalProductPage([]byte(`<html>Access denied</html>`), source, at); err == nil {
		t.Fatal("missing category treated as an empty menu")
	}
}

func TestFeaturedProductDiscoveryDoesNotDependOnPriorNames(t *testing.T) {
	source := FastFoodSource{ID: "jollibee", Name: "Jollibee", Market: "Singapore", Cities: []string{"Singapore"}, ProductPage: "https://jollibee.com.sg/our-deals"}
	page := []byte(`<div class="deal_wrapper"><div class="deal_box"><div class="deal_text_wrapper"><b>Jollibee's Garlic Chicken Burger!</b></div></div><div class="deal_box"><div class="deal_text_wrapper"><b>Drive Thru VIP 10% discount</b></div></div></div>`)
	rows, err := seasonalProductPage(page, source, time.Now())
	if err != nil || len(rows) != 1 || str(rows[0], "item") != "Garlic Chicken Burger" || str(rows[0], "kind") != "featured_menu" {
		t.Fatal(rows, err)
	}
}

func TestSeasonalPublicationExcludesUnverifiedHeadlinesAndRetiredProducts(t *testing.T) {
	at := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	base := Row{"chain": "Test", "chain_id": "test", "market": "Singapore", "city": "Singapore", "item": "Mango Kebab", "reason": "Limited time", "url": "https://example.com/menu", "checked": at.Format(time.RFC3339), "announced": at.AddDate(0, 0, -90).Format(time.RFC3339), "evidence": "operator_announcement", "announcement": true, "product_verified": true, "managed_source": "listing", "last_observed": at.Format(time.RFC3339), "source_status": "OK"}
	headline := clone(base)
	headline["item"] = "Expired promotion headline"
	delete(headline, "product_verified")
	retired := clone(base)
	retired["item"] = "Retired Kebab"
	retired["inactive"] = true
	rows, err := seasonalRecords([]Row{base, headline, retired}, at)
	if err != nil || len(rows) != 1 || str(rows[0], "item") != "Mango Kebab" {
		t.Fatal(rows, err)
	}
	// Old manual observations cannot be renewed just by fetching an old article.
	manual := clone(base)
	delete(manual, "managed_source")
	rows, err = seasonalRecords([]Row{manual}, at)
	if err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
}

func TestStructuredLimitedTimeCategoriesDiscoverReplacementProducts(t *testing.T) {
	source := FastFoodSource{ID: "crave", Name: "CRAVE", Market: "Singapore", Cities: []string{"Singapore"}, ProductPage: "https://cravenasilemak.oddle.me/en_SG"}
	page := []byte(`<script type="application/ld+json">{"@type":"Menu","hasMenuSection":[{"@type":"MenuSection","name":"Limited-Time Only","hasMenuItem":[{"@type":"MenuItem","name":"Curry Fish Nasi Lemak"}]},{"@type":"MenuSection","name":"Regular Menu","hasMenuItem":[{"@type":"MenuItem","name":"Regular Chicken Rice"}]}]}</script>`)
	rows, err := seasonalProductPage(page, source, time.Now())
	if err != nil || len(rows) != 1 || str(rows[0], "item") != "Curry Fish Nasi Lemak" {
		t.Fatal(rows, err)
	}
}

func TestLiveOperatorPageFixtures(t *testing.T) {
	if os.Getenv("FOOD_OPERATOR_HTML_FIXTURES") != "1" {
		t.Skip("optional downloaded public HTML fixtures")
	}
	for _, test := range []struct{ id, path, url string }{
		{"epik-kebabs", "/tmp/seasonal-epik-limited.html", "https://epikebabs.getz.co/Category/limited-time-menu.html"},
		{"jollibee", "/tmp/seasonal-jollibee-deals.html", "https://jollibee.com.sg/our-deals"},
		{"crave", "/tmp/seasonal-crave-oddle.html", "https://cravenasilemak.oddle.me/en_SG"},
	} {
		body, err := os.ReadFile(test.path)
		if err != nil {
			t.Fatal(err)
		}
		rows, err := seasonalProductPage(body, FastFoodSource{ID: test.id, Name: test.id, Market: "Singapore", Cities: []string{"Singapore"}, ProductPage: test.url}, time.Now())
		if err != nil || len(rows) == 0 {
			t.Fatal(test.id, rows, err)
		}
		t.Log(test.id, rows)
	}
}

func TestSeasonalRefreshNeverUsesOldProductURLsAsDiscoveryInputs(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		t.Error("old product URL fetched during discovery")
	}))
	defer srv.Close()
	root := t.TempDir()
	product := Row{"chain": "Test", "chain_id": "test", "city": "Singapore", "market": "Singapore", "item": "Yesterday's Chicken", "url": srv.URL + "/old-product", "reason": "Limited time", "evidence": "operator_announcement", "checked": now()}
	body, _ := json.Marshal([]Row{product})
	if err := os.WriteFile(filepath.Join(root, "seasonal.json"), body, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "fast-food-sources.json"), []byte(`[]`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := refreshSeasonal(context.Background(), newMemory(), root, 0); err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatal(calls)
	}
}
