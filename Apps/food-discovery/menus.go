package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/andybalholm/cascadia"
	"github.com/temoto/robotstxt"
	"golang.org/x/net/html"
)

// Names are explicit; only casing and whitespace are normalized. Brand variants stay distinct.
func restaurantName(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }

type MenuSource struct {
	ID            string   `json:"id"`
	Names         []string `json:"names"`
	URL           string   `json:"url"`
	Currency      string   `json:"currency"`
	Branch        string   `json:"branch,omitempty"`
	ItemSelector  string   `json:"item_selector"`
	NameSelector  string   `json:"name_selector"`
	PriceSelector string   `json:"price_selector,omitempty"`
	NextSelector  string   `json:"next_selector,omitempty"`
	RequirePrice  bool     `json:"require_price,omitempty"`
	MaxPages      int      `json:"max_pages,omitempty"`
	PriceNote     string   `json:"price_note,omitempty"`
	SourceKind    string   `json:"source_kind,omitempty"`
}

func readMenuSources(root string) ([]MenuSource, error) {
	b, e := os.ReadFile(filepath.Join(root, "menu-sources.json"))
	if os.IsNotExist(e) {
		return []MenuSource{}, nil
	}
	if e != nil {
		return nil, e
	}
	var sources []MenuSource
	if e = json.Unmarshal(b, &sources); e != nil {
		return nil, e
	}
	seen := map[string]bool{}
	for i := range sources {
		s := &sources[i]
		if s.ID == "" || seen[s.ID] || len(s.Names) == 0 {
			return nil, errors.New("menu source needs a unique id and restaurant names")
		}
		seen[s.ID] = true
		for _, n := range s.Names {
			if restaurantName(n) == "" {
				return nil, errors.New("empty menu restaurant name")
			}
		}
		if _, e = safeURL(s.URL); e != nil {
			return nil, e
		}
		if s.ItemSelector == "" || s.NameSelector == "" {
			return nil, errors.New("menu source needs item and name selectors")
		}
		for _, selector := range []string{s.ItemSelector, s.NameSelector, s.PriceSelector, s.NextSelector} {
			if selector != "" {
				if _, e = cascadia.Compile(selector); e != nil {
					return nil, fmt.Errorf("menu source %s: %w", s.ID, e)
				}
			}
		}
		if s.MaxPages == 0 {
			s.MaxPages = 1
		}
		if s.MaxPages < 1 || s.MaxPages > 5 {
			return nil, errors.New("menu max_pages must be between 1 and 5")
		}
	}
	return sources, nil
}
func nodeText(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && (n.Data == "script" || n.Data == "style" || n.Data == "noscript") {
			return
		}
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
			b.WriteByte(' ')
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return strings.Join(strings.Fields(b.String()), " ")
}
func selectText(n *html.Node, selector string) string {
	if selector == "" {
		return ""
	}
	sel, e := cascadia.Compile(selector)
	if e != nil {
		return ""
	}
	if v := cascadia.Query(n, sel); v != nil {
		return nodeText(v)
	}
	return ""
}

var bareSGDPrice = regexp.MustCompile(`(?i)^(?:from\s+)?\d{1,4}\.\d{2}(?:\s*[–-]\s*\d{1,4}\.\d{2})?$`)

var menuPrice = regexp.MustCompile(`(?i)(?:S\$|SGD|RM|MYR|\$)\s*\d[\d,.]*(?:\s*\+\+)?`)

func parseMenuPage(body []byte, source MenuSource, pageURL string) ([]Row, string, error) {
	doc, e := html.Parse(bytes.NewReader(body))
	if e != nil {
		return nil, "", e
	}
	selector, e := cascadia.Compile(source.ItemSelector)
	if e != nil {
		return nil, "", e
	}
	items := []Row{}
	seen := map[string]bool{}
	for _, n := range cascadia.QueryAll(doc, selector) {
		if source.SourceKind == "Third-party menu guide" {
			table := n.Parent
			for table != nil && table.Data != "table" {
				table = table.Parent
			}
			if table == nil {
				continue
			}
			header := strings.ToLower(selectText(table, "thead th:first-child"))
			if header == "" {
				header = strings.ToLower(selectText(table, "tr:first-child th:first-child"))
			}
			if header != "menu item" && header != "menu items" && header != "item" && header != "items" && header != "menu" {
				continue
			}
		}
		name := selectText(n, source.NameSelector)
		if len([]rune(name)) < 2 || len([]rune(name)) > 200 || menuPrice.MatchString(name) {
			continue
		}
		price := ""
		if source.PriceSelector != "" {
			sel, _ := cascadia.Compile(source.PriceSelector)
			prices := []string{}
			for _, p := range cascadia.QueryAll(n, sel) {
				for _, v := range menuPrice.FindAllString(nodeText(p), -1) {
					if len(prices) < 8 {
						prices = append(prices, v)
					}
				}
			}
			// A few publisher tables put SGD in the column heading, with
			// bare decimal prices in the cells. Accept only that explicit case.
			if len(prices) == 0 && source.SourceKind == "Third-party menu guide" && source.Currency == "SGD" {
				table := n.Parent
				for table != nil && table.Data != "table" {
					table = table.Parent
				}
				if table != nil && strings.Contains(strings.ToUpper(selectText(table, "thead th:last-child")), "SGD") {
					for _, p := range cascadia.QueryAll(n, sel) {
						value := nodeText(p)
						if bareSGDPrice.MatchString(value) {
							prices = append(prices, value)
						}
					}
				}
			}
			price = strings.Join(prices, " / ")
		}
		if source.RequirePrice && price == "" {
			continue
		}
		key := restaurantName(name)
		if seen[key] {
			continue
		}
		seen[key] = true
		items = append(items, Row{"name": name, "price": price, "currency": source.Currency, "url": pageURL})
	}
	next := ""
	if source.NextSelector != "" {
		sel, _ := cascadia.Compile(source.NextSelector)
		if n := cascadia.Query(doc, sel); n != nil {
			for _, a := range n.Attr {
				if a.Key == "href" {
					base, _ := safeURL(pageURL)
					ref, e := url.Parse(a.Val)
					if e != nil {
						continue
					}
					candidate := base.ResolveReference(ref)
					origin, _ := safeURL(source.URL)
					if _, e = safeURL(candidate.String()); e == nil && candidate.Scheme == origin.Scheme && candidate.Host == origin.Host && strings.HasPrefix(candidate.Path, origin.Path) {
						next = candidate.String()
					}
				}
			}
		}
	}
	return items, next, nil
}

// A disallowed or unavailable robots policy is reported, never bypassed.
func menuRobots(ctx context.Context, f *Fetcher, page string) error {
	u, e := safeURL(page)
	if e != nil {
		return e
	}
	robotsURL := u.Scheme + "://" + u.Host + "/robots.txt"
	b, _, _, e := f.cached(ctx, robotsURL)
	if e != nil {
		if e.Error() == "HTTP 404" {
			return nil
		}
		return fmt.Errorf("robots policy unavailable: %w", e)
	}
	policy, e := robotstxt.FromBytes(b)
	if e != nil {
		return fmt.Errorf("invalid robots policy: %w", e)
	}
	path := u.EscapedPath()
	if u.RawQuery != "" {
		path += "?" + u.RawQuery
	}
	if !policy.TestAgent(path, "PersonalFoodDiscovery") {
		return errors.New("menu path disallowed by robots.txt")
	}
	return nil
}
func collectMenu(ctx context.Context, f *Fetcher, source MenuSource) (Row, error) {
	page := source.URL
	seenPages := map[string]bool{}
	seenItems := map[string]bool{}
	items := []Row{}
	pages := []string{}
	fetched := ""
	partial := false
	for page != "" {
		if seenPages[page] {
			return nil, errors.New("menu pagination loop")
		}
		seenPages[page] = true
		if len(pages) >= source.MaxPages {
			partial = true
			break
		}
		if e := menuRobots(ctx, f, page); e != nil {
			return nil, e
		}
		b, stamp, mode, e := f.cached(ctx, page)
		if e != nil {
			return nil, e
		}
		if bytes.HasPrefix(bytes.TrimSpace(b), []byte("%PDF")) {
			return nil, errors.New("PDF menu needs a text extractor; no dishes inferred")
		}
		rows, next, e := parseMenuPage(b, source, page)
		if e != nil {
			return nil, e
		}
		if len(rows) == 0 {
			return nil, errors.New("no menu items found; source markup may have changed")
		}
		if fetched == "" || stamp < fetched {
			fetched = stamp
		}
		pages = append(pages, page)
		for _, r := range rows {
			k := restaurantName(str(r, "name"))
			if seenItems[k] {
				continue
			}
			seenItems[k] = true
			items = append(items, r)
			if len(items) > 500 {
				return nil, errors.New("menu exceeds 500-item limit")
			}
		}
		if next != "" && mode == "fetched" {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Second):
			}
		}
		page = next
	}
	if len(items) == 0 {
		return nil, errors.New("no menu items collected")
	}
	return Row{"id": source.ID, "names": source.Names, "branch": source.Branch, "url": source.URL, "currency": source.Currency, "items": items, "pages": pages, "fetched": fetched, "checked": now(), "partial": partial, "source_kind": menuSourceKind(source), "price_note": source.PriceNote}, nil
}
func refreshMenus(ctx context.Context, s Store, root string, hours float64) error {
	sources, e := readMenuSources(root)
	if e != nil {
		return e
	}
	f := newFetcher(s, hours)
	for _, source := range sources {
		r, e := collectMenu(ctx, f, source)
		if e != nil {
			if e = health(ctx, s, "Menu · "+source.Names[0], "ERROR", e.Error()+". Previous menu retained if available.", ""); e != nil {
				return e
			}
			continue
		}
		if e = s.Put(ctx, "menus", source.ID, r, false); e != nil {
			return e
		}
		status := "OK"
		if r["partial"] == true {
			status = "PARTIAL"
		}
		if e = health(ctx, s, "Menu · "+source.Names[0], status, fmt.Sprintf("%d dishes from %d pages (%s)", len(r["items"].([]Row)), len(r["pages"].([]string)), menuSourceKind(source)), str(r, "fetched")); e != nil {
			return e
		}
	}
	return nil
}
func asRows(v any) []Row {
	b, _ := json.Marshal(v)
	rs := []Row{}
	_ = json.Unmarshal(b, &rs)
	return rs
}
func asStrings(v any) []string {
	b, _ := json.Marshal(v)
	ss := []string{}
	_ = json.Unmarshal(b, &ss)
	return ss
}
func menuSummary(m Row) Row {
	c := clone(m)
	delete(c, "items")
	c["item_count"] = len(asRows(m["items"]))
	return c
}
func attachMenus(restaurants []Row, menus []Row) {
	byName := map[string][]Row{}
	byOutlet := map[string][]Row{}
	for _, m := range menus {
		keys := asStrings(m["outlet_keys"])
		if len(keys) > 0 {
			for _, key := range keys {
				byOutlet[key] = append(byOutlet[key], m)
			}
			continue
		}
		for _, name := range asStrings(m["names"]) {
			key := restaurantName(name)
			byName[key] = append(byName[key], m)
		}
	}
	for _, r := range restaurants {
		chain := []Row{}
		branch := append([]Row{}, byOutlet[str(r, "outlet_key")]...)
		for _, m := range byName[restaurantName(str(r, "name"))] {
			if str(m, "branch") == "" {
				chain = append(chain, m)
			} else if restaurantName(str(m, "branch")) == restaurantName(str(r, "address")) {
				branch = append(branch, m)
			}
		}
		// A virtual brand can share a host's certificate/address. A host's menu
		// is not evidence of that virtual brand's dishes.
		if strings.ReplaceAll(chainName(str(r, "name")), " ", "") == "morebatter" {
			valid := []Row{}
			for _, m := range branch {
				if str(m, "source_kind") != "Third-party menu listing" || strings.Contains(str(m, "url"), "more-batter") {
					valid = append(valid, m)
				}
			}
			branch = valid
		}
		selected := chain
		scope := "Shared chain menu"
		if len(branch) > 0 {
			selected = branch
			scope = "Branch menu"
		}
		summaries := []Row{}
		items := []Row{}
		seen := map[string]bool{}
		for _, m := range selected {
			summaries = append(summaries, menuSummary(m))
			for _, v := range asRows(m["items"]) {
				key := restaurantName(str(v, "name"))
				if !seen[key] {
					seen[key] = true
					items = append(items, v)
				}
			}
		}
		r["menus"] = summaries
		r["menu_scope"] = scope
		r["menu_items"] = items
	}
}

func validateOpening(r Row) error {
	date := str(r, "opening_date")
	if date == "" {
		return nil
	}
	if _, e := time.Parse("2006-01-02", date); e != nil {
		return fmt.Errorf("invalid opening date for %s: %w", str(r, "name"), e)
	}
	if _, e := safeURL(str(r, "opening_url")); e != nil {
		return fmt.Errorf("opening date for %s needs an opening_url", str(r, "name"))
	}
	return nil
}

// Known opening dates sort first. Discovery dates only break ties among unknown openings.
func sortRestaurants(rows []Row, mode string) {
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if mode == "name" {
			return restaurantName(str(a, "name")) < restaurantName(str(b, "name"))
		}
		key := "opening_date"
		if mode == "discovery" {
			key = "first_seen"
		}
		x, y := str(a, key), str(b, key)
		if x != y {
			return x > y
		}
		if key == "opening_date" && x == "" {
			x, y = str(a, "first_seen"), str(b, "first_seen")
			if x != y {
				return x > y
			}
		}
		return restaurantName(str(a, "name")) < restaurantName(str(b, "name"))
	})
}

func attachOpenings(restaurants []Row, root string) error {
	rows, e := readRows(filepath.Join(root, "openings.json"))
	if os.IsNotExist(e) {
		return nil
	}
	if e != nil {
		return e
	}
	seen := map[string]bool{}
	for _, opening := range rows {
		for _, key := range []string{"name", "city", "address", "opening_date", "opening_url"} {
			if str(opening, key) == "" {
				return fmt.Errorf("opening record missing %s", key)
			}
		}
		if e = validateOpening(opening); e != nil {
			return e
		}
		key := restaurantName(str(opening, "name")) + "|" + str(opening, "city") + "|" + restaurantName(str(opening, "address"))
		if seen[key] {
			return errors.New("duplicate opening record for an outlet")
		}
		seen[key] = true
		for _, r := range restaurants {
			if restaurantName(str(r, "name")) == restaurantName(str(opening, "name")) && r["city"] == opening["city"] && restaurantName(str(r, "address")) == restaurantName(str(opening, "address")) {
				for _, field := range []string{"opening_date", "opening_url", "opening_note"} {
					r[field] = opening[field]
				}
			}
		}
	}
	return nil
}

func menuSourceKind(source MenuSource) string {
	if source.SourceKind != "" {
		return source.SourceKind
	}
	return "Official menu"
}
