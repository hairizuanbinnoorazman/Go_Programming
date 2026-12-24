package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMenuItemsAndPrices(t *testing.T) {
	source := MenuSource{ItemSelector: ".dish", NameSelector: ".name", PriceSelector: ".price", RequirePrice: true}
	body := `<div class="dish"><span class="name">Chicken &amp; Mushroom <br>Ramen</span><span class="price">SGD 14.90</span></div><div class="dish"><span class="name">Opening hours</span></div><div class="dish"><span class="name">Chicken &amp; Mushroom Ramen</span><span class="price">$14.90</span></div><a class="next" href="https://other.example/menu">Next</a>`
	source.URL = "https://example.com/menu/"
	source.NextSelector = ".next"
	rows, next, e := parseMenuPage([]byte(body), source, source.URL)
	if e != nil || len(rows) != 1 || next != "" {
		t.Fatal(rows, next, e)
	}
	if rows[0]["name"] != "Chicken & Mushroom Ramen" || rows[0]["price"] != "SGD 14.90" {
		t.Fatal(rows)
	}
}

func TestMenuBarePriceCurrencyInInlineTableHeader(t *testing.T) {
	source := MenuSource{Currency: "SGD", SourceKind: "Third-party menu guide", ItemSelector: "table tbody tr", NameSelector: "td:first-child", PriceSelector: "td:last-child", RequirePrice: true}
	body := `<table><tbody><tr><th>Item</th><th>Price (S$)</th></tr><tr><td>Chicken Pie</td><td>3.00</td></tr></tbody></table><table><tbody><tr><th>Item</th><th>Price</th></tr><tr><td>Ambiguous currency pie</td><td>4.00</td></tr></tbody></table>`
	rows, _, err := parseMenuPage([]byte(body), source, "https://example.com/menu")
	if err != nil || len(rows) != 1 || str(rows[0], "name") != "Chicken Pie" || str(rows[0], "price") != "3.00" {
		t.Fatal(rows, err)
	}
}

func TestStructuredMenuRequiresMenuItemsAndExplicitMatchingOffers(t *testing.T) {
	source := MenuSource{Format: "jsonld-menu", Currency: "SGD", RequirePrice: true}
	body := `<script type="application/ld+json">{"@graph":[{"@type":"MenuSection","name":"Pizzas"},{"@type":"Product","name":"Unrelated inventory","offers":{"price":10,"priceCurrency":"SGD"}},{"@type":"MenuItem","name":"Chicken Pizza","offers":{"price":31.2,"priceCurrency":"SGD"}},{"@type":"MenuItem","name":"Wrong market","offers":{"price":12,"priceCurrency":"MYR"}},{"@type":"MenuItem","name":"Unlabelled price","offers":{"price":12}},{"@type":"MenuItem","name":"Chicken Pizza","offers":{"price":31.2,"priceCurrency":"SGD"}},{"@type":"MenuItem","name":"Free item","offers":{"price":"0.0","priceCurrency":"SGD"}}]}</script>`
	rows, next, err := parseMenuPage([]byte(body), source, "https://example.com/menu")
	if err != nil || next != "" || len(rows) != 1 || str(rows[0], "name") != "Chicken Pizza" || str(rows[0], "price") != "SGD 31.2" {
		t.Fatal(rows, next, err)
	}
}
func TestChainMenuSharingAndBranchOverride(t *testing.T) {
	rs := []Row{{"name": "  Woke  Ramen ", "address": "A"}, {"name": "WOKE RAMEN", "address": "B"}, {"name": "Different Ramen", "address": "C"}}
	menus := []Row{{"names": []string{"WOKE RAMEN"}, "items": []Row{{"name": "Chain ramen"}}}, {"names": []string{"woke ramen"}, "branch": "B", "items": []Row{{"name": "Branch special"}}}}
	attachMenus(rs, menus)
	if asRows(rs[0]["menu_items"])[0]["name"] != "Chain ramen" {
		t.Fatal(rs[0])
	}
	if asRows(rs[1]["menu_items"])[0]["name"] != "Branch special" {
		t.Fatal(rs[1])
	}
	if len(asRows(rs[2]["menu_items"])) != 0 {
		t.Fatal("menu assigned to unrelated brand")
	}
}
func TestOpeningSortAndValidation(t *testing.T) {
	rs := []Row{{"name": "Unknown newer discovery", "first_seen": "2026-12-20"}, {"name": "Older opening", "opening_date": "2025-01-01"}, {"name": "Newest opening", "opening_date": "2026-12-01"}, {"name": "Unknown old discovery", "first_seen": "2026-01-01"}}
	sortRestaurants(rs, "opening")
	if rs[0]["name"] != "Newest opening" || rs[1]["name"] != "Older opening" || rs[2]["name"] != "Unknown newer discovery" {
		t.Fatal(rs)
	}
	sortRestaurants(rs, "discovery")
	if rs[0]["name"] != "Unknown newer discovery" {
		t.Fatal(rs)
	}
	if validateOpening(Row{"name": "Test", "opening_date": "2026-01-01"}) == nil {
		t.Fatal("unsourced opening accepted")
	}
	if e := validateOpening(Row{"name": "Test", "opening_date": "2026-01-01", "opening_url": "https://example.com/opening"}); e != nil {
		t.Fatal(e)
	}
}
func TestMenuRefreshRobotsPaginationAndFailureRetention(t *testing.T) {
	ctx := context.Background()
	m := newMemory()
	requests := map[string]int{}
	fail := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests[r.URL.Path]++
		switch r.URL.Path {
		case "/robots.txt":
			_, _ = w.Write([]byte("User-agent: *\nDisallow: /private\n"))
		case "/menu/":
			if fail {
				http.Error(w, "unavailable", 503)
				return
			}
			_, _ = w.Write([]byte(`<div class="dish"><h3>Truffle Ramen</h3></div><a rel="next" href="/menu/2">Next</a>`))
		case "/menu/2":
			_, _ = w.Write([]byte(`<div class="dish"><h3>Chicken Gyoza</h3></div>`))
		case "/private/":
			t.Error("disallowed menu fetched")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	root := t.TempDir()
	sources := []MenuSource{{ID: "test", Names: []string{"Test Ramen"}, URL: srv.URL + "/menu/", ItemSelector: ".dish", NameSelector: "h3", NextSelector: "a[rel=next]", MaxPages: 3}}
	b, _ := json.Marshal(sources)
	_ = os.WriteFile(filepath.Join(root, "menu-sources.json"), b, 0600)
	if e := refreshMenus(ctx, m, root, 24); e != nil {
		t.Fatal(e)
	}
	saved, e := m.Get(ctx, "menus", "test")
	if e != nil || len(asRows(saved["items"])) != 2 {
		t.Fatal(saved, e)
	}
	before := requests["/menu/"]
	if e = refreshMenus(ctx, m, root, 24); e != nil {
		t.Fatal(e)
	}
	if requests["/menu/"] != before {
		t.Fatal("fresh menu fetched again")
	}
	fail = true
	if e = refreshMenus(ctx, m, root, 0); e != nil {
		t.Fatal(e)
	}
	saved, _ = m.Get(ctx, "menus", "test")
	h, _ := m.Get(ctx, "health", "Menu · Test Ramen")
	if len(asRows(saved["items"])) != 2 || h["status"] != "ERROR" {
		t.Fatal("previous successful menu not retained", saved, h)
	}
	f := newFetcher(m, 24)
	if e = menuRobots(ctx, f, srv.URL+"/private/"); e == nil {
		t.Fatal("robots prohibition ignored")
	}
}
func TestMenuPaginationIsBounded(t *testing.T) {
	source := MenuSource{ID: "test", Names: []string{"Test"}, URL: "https://example.com/menu/", ItemSelector: ".dish", NameSelector: "h3", NextSelector: "a[rel=next]", MaxPages: 1}
	m := newMemory()
	ctx := context.Background()
	stamp := now()
	if e := saveCache(ctx, m, "https://example.com/robots.txt", []byte("User-agent: *\nAllow: /"), "", "", stamp); e != nil {
		t.Fatal(e)
	}
	if e := saveCache(ctx, m, source.URL, []byte(`<div class="dish"><h3>First dish</h3></div><a rel="next" href="/menu/2">Next</a>`), "", "", stamp); e != nil {
		t.Fatal(e)
	}
	result, e := collectMenu(ctx, newFetcher(m, 24), source)
	if e != nil || result["partial"] != true || len(result["items"].([]Row)) != 1 {
		t.Fatal(result, e)
	}
}
func TestConfiguredMenusAgainstFetchedPages(t *testing.T) {
	root := os.Getenv("MENU_FIXTURE_DIR")
	if root == "" {
		t.Skip("set MENU_FIXTURE_DIR for downloaded official-page smoke tests")
	}
	sources, e := readMenuSources(".")
	if e != nil {
		t.Fatal(e)
	}
	files := map[string]string{"woke-ramen": "woke-menu.html", "the-ramen-stall": "ramen.html", "phat-bee": "phat.html", "more-batter": "food-discovery-more-batter-menu.html", "guide-mr-bean": "food-menu-guide-sample.html"}
	for _, source := range sources {
		if files[source.ID] == "" {
			continue
		}
		b, e := os.ReadFile(filepath.Join(root, files[source.ID]))
		if e != nil {
			t.Fatal(e)
		}
		rows, next, e := parseMenuPage(b, source, source.URL)
		if e != nil || len(rows) < 10 {
			t.Fatal(source.ID, len(rows), e)
		}
		t.Logf("%s: %d dishes; pagination=%t", source.ID, len(rows), next != "")
		if source.ID == "woke-ramen" {
			found := false
			for _, r := range rows {
				if strings.Contains(str(r, "name"), "Chicken Katsu Collagen") {
					found = true
					if r["price"] != "$14.90" {
						t.Fatal(r)
					}
				}
			}
			if !found {
				t.Fatal("missing known WOKE dish")
			}
		}
	}
}

func TestOpeningDateIsOutletSpecific(t *testing.T) {
	rs := []Row{{"name": "WOKE RAMEN", "city": "Singapore", "address": "1 SENGKANG SQUARE #03-13 COMPASS ONE 545078"}, {"name": "WOKE RAMEN", "city": "Singapore", "address": "80 AIRPORT BOULEVARD #03-19 CHANGI AIRPORT TERMINAL 1, RIGHT PART OF 819642"}}
	if e := attachOpenings(rs, "."); e != nil {
		t.Fatal(e)
	}
	if rs[0]["opening_date"] != "2024-04-01" || str(rs[1], "opening_date") != "" {
		t.Fatal("opening date leaked across chain branches", rs)
	}
}

func TestMapLinksUseOutletAddressAndEncodeParameters(t *testing.T) {
	rows := []Row{{"name": "A&B Ramen", "city": "Singapore", "address": "1 Sengkang Square #03-13"}, {"name": "DIN", "city": "Kuala Lumpur", "address": "Brand variant only; confirm the specific outlet"}}
	attachMapLinks(rows)
	u, e := url.Parse(str(rows[0], "maps_url"))
	if e != nil {
		t.Fatal(e)
	}
	if u.Host != "www.google.com" || u.Query().Get("api") != "1" || u.Query().Get("query") != "A&B Ramen, 1 Sengkang Square #03-13, Singapore" {
		t.Fatal(u)
	}
	u, _ = url.Parse(str(rows[1], "maps_url"))
	if u.Query().Get("query") != "DIN, Kuala Lumpur" || rows[1]["address_known"] != false {
		t.Fatal(rows[1])
	}
}

func TestThirdPartyGuideExcludesCategoryRanges(t *testing.T) {
	source := MenuSource{Names: []string{"MR BEAN"}, Currency: "SGD", SourceKind: "Third-party menu guide", ItemSelector: "table tbody tr", NameSelector: "td:first-child", PriceSelector: "td:last-child", RequirePrice: true}
	body := []byte(`<table><thead><tr><th>Category</th><th>Price Range (SGD)</th></tr></thead><tbody><tr><td>Pancakes</td><td>SGD 2.20 – SGD 2.90</td></tr></tbody></table><table><thead><tr><th>Menu Item</th><th>Price</th></tr></thead><tbody><tr><td>Cheese Pancake</td><td>SGD 2.70</td></tr></tbody></table>`)
	items, _, e := parseMenuPage(body, source, "https://example.com/menu")
	if e != nil || len(items) != 1 || str(items[0], "name") != "Cheese Pancake" {
		t.Fatal(items, e)
	}
}

func TestMoreBatterDoesNotInheritHostMenu(t *testing.T) {
	rows := []Row{{"name": "MORE BATTER", "outlet_key": "shared-host"}}
	attachMenus(rows, []Row{{"names": []string{"Swensen's"}, "outlet_keys": []string{"shared-host"}, "url": "https://example.com/swensens", "source_kind": "Third-party menu listing", "items": []Row{{"name": "Host Ice Cream"}}}, {"names": []string{"MORE BATTER"}, "url": "https://morebatter.com.sg/menu", "items": []Row{{"name": "K-Wings", "price": "$10.90"}}}})
	items := asRows(rows[0]["menu_items"])
	if len(items) != 1 || str(items[0], "name") != "K-Wings" {
		t.Fatal(items)
	}
}

func TestGuideCurrencyMustBeExplicitForBarePrices(t *testing.T) {
	source := MenuSource{Currency: "SGD", SourceKind: "Third-party menu guide", ItemSelector: "table tbody tr", NameSelector: "td:first-child", PriceSelector: "td:last-child", RequirePrice: true}
	body := `<table><thead><tr><th>Menu Item</th><th>Price (SGD)</th></tr></thead><tbody><tr><td>Beef Pepper Rice</td><td>from 17.50</td></tr><tr><td>Miso Soup</td><td>2.70</td></tr><tr><td>Not a price</td><td>2026</td></tr></tbody></table>`
	items, _, e := parseMenuPage([]byte(body), source, "https://example.com/menu")
	if e != nil || len(items) != 2 || str(items[0], "price") != "from 17.50" {
		t.Fatal(items, e)
	}
	items, _, _ = parseMenuPage([]byte(strings.ReplaceAll(body, "(SGD)", "")), source, "https://example.com/menu")
	if len(items) != 0 {
		t.Fatal("currency guessed", items)
	}
}

func TestDownloadedAdditionalChainMenus(t *testing.T) {
	root := os.Getenv("MENU_ADDITIONAL_FIXTURES")
	if root == "" {
		t.Skip("set MENU_ADDITIONAL_FIXTURES for downloaded public page checks")
	}
	sources, e := readMenuSources(".")
	if e != nil {
		t.Fatal(e)
	}
	files := map[string]string{"arnolds-singapore-guide": "food-new-menu-.html", "dominos-singapore-official": "food-new-menu-menu-pizza.html", "more-batter": "food-discovery-more-batter-menu.html", "guide-mr-bean": "food-menu-guide-sample.html", "guide-pepper-lunch": "food-guide-pepper-lunch-menu-singapore.html", "guide-sanook-kitchen": "food-guide-sanook-kitchen-menu-singapore.html", "bakeinc-official": "food-bakeinc-products.html", "munchi-official-beverages": "food-munchi-menu.html", "kopi-tarts-official": "food-kopi-tarts.html", "dough-culture-official": "food-dough-culture.html"}
	for _, source := range sources {
		if files[source.ID] == "" {
			continue
		}
		body, e := os.ReadFile(filepath.Join(root, files[source.ID]))
		if e != nil {
			t.Fatal(e)
		}
		items, _, e := parseMenuPage(body, source, source.URL)
		minimum := 10
		if source.ID == "munchi-official-beverages" || source.ID == "kopi-tarts-official" {
			minimum = 6
		}
		if e != nil || len(items) < minimum {
			t.Fatal(source.ID, len(items), e)
		}
		t.Log(source.ID, len(items))
	}
}

func TestDownloadedMenuGuideProposals(t *testing.T) {
	path := os.Getenv("MENU_GUIDE_PROPOSALS")
	cache := os.Getenv("MENU_GUIDE_CACHE")
	if path == "" || cache == "" {
		t.Skip("optional downloaded menu guide fixtures")
	}
	b, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	var sources []MenuSource
	if e = json.Unmarshal(b, &sources); e != nil {
		t.Fatal(e)
	}
	approved := []MenuSource{}
	report := []Row{}
	for _, source := range sources {
		body, e := os.ReadFile(filepath.Join(cache, id(source.URL)+".html"))
		if e != nil {
			t.Fatal(e)
		}
		items, _, e := parseMenuPage(body, source, source.URL)
		if e != nil {
			t.Fatal(source.ID, e)
		}
		if len(items) >= 2 {
			approved = append(approved, source)
		}
		examples := []string{}
		for _, item := range items[:min(3, len(items))] {
			examples = append(examples, str(item, "name"))
		}
		report = append(report, Row{"url": source.URL, "currency": source.Currency, "names": source.Names, "items": len(items), "examples": examples})
	}
	if len(approved) < 30 {
		t.Fatal("Too few valid source templates", len(approved))
	}
	if out := os.Getenv("MENU_GUIDE_APPROVED_OUT"); out != "" {
		data, _ := json.MarshalIndent(approved, "", "  ")
		if e = os.WriteFile(out, data, 0600); e != nil {
			t.Fatal(e)
		}
		data, _ = json.MarshalIndent(report, "", "  ")
		os.WriteFile(out+".report.json", data, 0600)
	}
	t.Logf("%d of %d sources contain at least two explicit menu rows", len(approved), len(sources))
}

func TestPrepareDownloadedMenuSnapshot(t *testing.T) {
	out := os.Getenv("MENU_PREPARE_SNAPSHOT")
	if out == "" {
		t.Skip("optional downloaded-source snapshot preparation")
	}
	livePath := os.Getenv("MENU_LIVE_FIXTURE")
	cache := os.Getenv("MENU_GUIDE_CACHE")
	operatorCache := os.Getenv("MENU_OPERATOR_CACHE")
	if livePath == "" || cache == "" {
		t.Fatal("missing source fixtures")
	}
	b, e := os.ReadFile(livePath)
	if e != nil {
		t.Fatal(e)
	}
	var live struct {
		Outlets []Row `json:"outlets"`
	}
	if e = json.Unmarshal(b, &live); e != nil {
		t.Fatal(e)
	}
	sources, e := readMenuSources(".")
	if e != nil {
		t.Fatal(e)
	}
	snapshot := CatalogueSnapshot{}
	sourcesUsed := 0
	for _, source := range sources {
		body, e := os.ReadFile(filepath.Join(cache, id(source.URL)+".html"))
		if e != nil && operatorCache != "" {
			body, e = os.ReadFile(filepath.Join(operatorCache, id(source.URL)+".html"))
		}
		if e != nil {
			continue
		}
		items, _, e := parseMenuPage(body, source, source.URL)
		if e != nil || len(items) < 2 {
			continue
		}
		keys := []string{}
		for _, r := range live.Outlets {
			if !menuInCity(Row{"currency": source.Currency}, str(r, "city")) {
				continue
			}
			found := false
			for _, name := range source.Names {
				if restaurantName(name) == restaurantName(str(r, "name")) {
					found = true
				}
			}
			if found {
				keys = append(keys, str(r, "key"))
			}
		}
		if len(keys) == 0 {
			continue
		}
		sourcesUsed++
		snapshot.Menus = append(snapshot.Menus, Row{"id": source.ID, "names": source.Names, "brands": source.Brands, "outlet_keys": keys, "scope": "shared", "url": source.URL, "currency": source.Currency, "items": items, "fetched": now(), "checked": now(), "partial": true, "source_kind": menuSourceKind(source), "price_note": source.PriceNote})
	}
	if sourcesUsed < 30 {
		t.Fatal("too few valid source menus", sourcesUsed)
	}
	data, e := json.MarshalIndent(snapshot, "", "  ")
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(out, data, 0600); e != nil {
		t.Fatal(e)
	}
	t.Logf("Prepared %d sourced menu records", sourcesUsed)
}
