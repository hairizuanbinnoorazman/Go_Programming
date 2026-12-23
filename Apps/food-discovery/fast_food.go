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
	"unicode"

	"github.com/andybalholm/cascadia"
	"golang.org/x/net/html"
)

type FastFoodSource struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Market      string   `json:"market"`
	Cities      []string `json:"cities"`
	Aliases     []string `json:"aliases"`
	URL         string   `json:"url"`
	Checked     string   `json:"checked"`
	HalalStatus string   `json:"halal_status"`
	References  []Row    `json:"references"`
}

func readFastFoodSources(root string) ([]FastFoodSource, error) {
	b, e := os.ReadFile(filepath.Join(root, "fast-food-sources.json"))
	if e != nil {
		return nil, e
	}
	var sources []FastFoodSource
	if e = json.Unmarshal(b, &sources); e != nil {
		return nil, e
	}
	seen := map[string]bool{}
	for _, s := range sources {
		key := s.ID + "|" + s.Market
		if s.ID == "" || s.Name == "" || len(s.Cities) == 0 || seen[key] || (s.Market != "Singapore" && s.Market != "Malaysia") {
			return nil, errors.New("invalid or duplicate fast-food source")
		}
		seen[key] = true
		if _, e = safeURL(s.URL); e != nil {
			return nil, e
		}
		for _, r := range s.References {
			if _, e = safeURL(str(r, "url")); e != nil {
				return nil, e
			}
		}
	}
	return sources, nil
}

func chainName(s string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(s, "'", ""), "’", "")), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }), " ")
}
func matchesChain(name string, s FastFoodSource) bool {
	name = " " + chainName(name) + " "
	for _, alias := range append([]string{s.Name}, s.Aliases...) {
		if strings.Contains(name, " "+chainName(alias)+" ") {
			return true
		}
	}
	return false
}

// One record per chain and market, regardless of how many sources/outlets match.
func fastFoodRecords(sources []FastFoodSource, outlets, healthRows, leads []Row) []Row {
	rows := []Row{}
	for _, s := range sources {
		row := Row{"chain_id": s.ID, "name": s.Name, "market": s.Market, "cities": s.Cities, "url": s.URL, "status": s.HalalStatus, "checked": s.Checked, "references": append([]Row{}, s.References...), "outlets": []Row{}, "announcements": []Row{}, "collection_status": "Not checked yet"}
		matches := []Row{}
		seen := map[string]bool{}
		for _, outlet := range outlets {
			inCity := false
			for _, city := range s.Cities {
				if city == str(outlet, "city") {
					inCity = true
				}
			}
			if !inCity || !matchesChain(str(outlet, "name"), s) {
				continue
			}
			key := strings.ToLower(strings.TrimSpace(str(outlet, "address")))
			if seen[key] {
				continue
			}
			seen[key] = true
			matches = append(matches, Row{"name": outlet["name"], "address": outlet["address"], "outlet_key": outlet["key"], "city": outlet["city"], "checked": outlet["last_seen"], "url": outlet["source"]})
		}
		sort.Slice(matches, func(i, j int) bool { return str(matches[i], "address") < str(matches[j], "address") })
		row["outlets"] = matches
		if len(matches) > 0 {
			row["status"] = "MUIS outlet observations; check current certificate"
			if s.Market != "Singapore" {
				row["status"] = "Independent JAKIM mirror observations; check current certificate"
			}
		}
		for _, h := range healthRows {
			if str(h, "source") == "Fast food · "+s.ID+" · "+s.Market {
				row["collection_status"] = h["status"]
				row["collection_detail"] = h["detail"]
				row["collected"] = h["checked"]
				if a, ok := h["announcements"]; ok {
					row["announcements"] = a
				}
			}
		}
		announcements := asRows(row["announcements"])
		if announcements == nil {
			announcements = []Row{}
		}
		seenLinks := map[string]bool{}
		for _, a := range announcements {
			seenLinks[str(a, "url")] = true
		}
		for _, lead := range leads {
			inMarket := false
			for _, city := range s.Cities {
				if str(lead, "city") == city {
					inMarket = true
				}
			}
			if !inMarket || !matchesChain(str(lead, "title"), s) {
				continue
			}
			link, err := canonical(str(lead, "url"))
			if err != nil || seenLinks[link] {
				continue
			}
			seenLinks[link] = true
			announcements = append(announcements, Row{"title": lead["title"], "url": link, "source": lead["source"], "status": "Publisher lead; seasonal and availability review needed"})
		}
		row["announcements"] = announcements
		rows = append(rows, row)
	}
	return rows
}

// Keep one chain card while preserving the menu sources for each outlet. Price
// options are explicit; a price observed at one branch is not asserted for all.
func attachChainMenus(chains, menus []Row) {
	for _, chain := range chains {
		outlets := asRows(chain["outlets"])
		items := []Row{}
		byName := map[string]Row{}
		seenPrice := map[string]bool{}
		covered := 0
		if len(outlets) > 0 {
			attachMenus(outlets, menus)
		}
		for _, outlet := range outlets {
			dishes := asRows(outlet["menu_items"])
			outlet["menu_item_count"] = len(dishes)
			if len(dishes) > 0 {
				covered++
			}
			for _, dish := range dishes {
				key := restaurantName(str(dish, "name"))
				item := byName[key]
				if item == nil {
					item = Row{"name": dish["name"], "price_options": []Row{}}
					byName[key] = item
					items = append(items, item)
				}
				priceKey := key + "|" + str(dish, "currency") + "|" + str(dish, "price")
				if !seenPrice[priceKey] && str(dish, "price") != "" {
					seenPrice[priceKey] = true
					item["price_options"] = append(item["price_options"].([]Row), Row{"price": dish["price"], "currency": dish["currency"], "url": dish["url"]})
				}
			}
			delete(outlet, "menu_items")
		}
		sort.Slice(items, func(i, j int) bool { return str(items[i], "name") < str(items[j], "name") })
		chain["outlets"] = outlets
		chain["menu_items"] = items
		chain["menu_outlet_count"] = covered
	}
}

var announcementWords = regexp.MustCompile(`(?i)\b(?:limited|seasonal|festive|new|returns?|christmas|prosperity|ramadan|raya|maple)\b`)

// These links are review leads, never automatically promoted to seasonal products.
func fastFoodAnnouncements(body []byte, page string) ([]Row, error) {
	doc, e := html.Parse(bytes.NewReader(body))
	if e != nil {
		return nil, e
	}
	title := strings.ToLower(selectText(doc, "title"))
	if strings.Contains(title, "just a moment") || strings.Contains(title, "access denied") || strings.Contains(title, "attention required") || bytes.Contains(body, []byte("cf-chl-")) {
		return nil, errors.New("website returned an access challenge; manual source check needed")
	}
	base, e := safeURL(page)
	if e != nil {
		return nil, e
	}
	rows := []Row{}
	seen := map[string]bool{}
	for _, n := range cascadia.QueryAll(doc, cascadia.MustCompile("a[href]")) {
		title := nodeText(n)
		for _, image := range cascadia.QueryAll(n, cascadia.MustCompile("img[alt]")) {
			for _, a := range image.Attr {
				if a.Key == "alt" {
					title += " " + a.Val
				}
			}
		}
		title = strings.Join(strings.Fields(title), " ")
		if len(title) < 5 || len(title) > 180 || !announcementWords.MatchString(title) || !foodWords.MatchString(title) {
			continue
		}
		for _, attr := range n.Attr {
			if attr.Key == "href" {
				ref, e := url.Parse(attr.Val)
				if e != nil {
					continue
				}
				u := base.ResolveReference(ref)
				if u.Host != base.Host || u.Scheme != base.Scheme {
					continue
				}
				link, e := canonical(u.String())
				if e != nil || seen[link] {
					continue
				}
				seen[link] = true
				rows = append(rows, Row{"title": title, "url": link, "status": "Needs seasonal and availability review"})
			}
		}
		if len(rows) >= 30 {
			break
		}
	}
	return rows, nil
}

func refreshFastFood(ctx context.Context, s Store, root string, hours float64) error {
	sources, e := readFastFoodSources(root)
	if e != nil {
		return e
	}
	f := newFetcher(s, hours)
	for _, source := range sources {
		if e = ctx.Err(); e != nil {
			return e
		}
		name := "Fast food · " + source.ID + " · " + source.Market
		row := Row{"source": name, "checked": now(), "status": "REVIEW", "url": source.URL, "announcements": []Row{}}
		var body []byte
		// Bound slow sources so the complete watchlist fits within the refresh job.
		pageCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		e = menuRobots(pageCtx, f, source.URL)
		if e == nil {
			body, _, _, e = f.cached(pageCtx, source.URL)
		}
		cancel()
		var links []Row
		if e == nil {
			links, e = fastFoodAnnouncements(body, source.URL)
		}
		if e != nil {
			row["status"] = "ERROR"
			row["detail"] = e.Error()
			old, err := s.Get(ctx, "health", name)
			if err != nil && !errors.Is(err, errMissing) {
				return err
			}
			if old != nil {
				if old["announcements"] != nil {
					row["announcements"] = old["announcements"]
				}
				row["success"] = old["success"]
			}
		} else {
			row["announcements"] = links
			row["success"] = now()
			row["detail"] = fmt.Sprintf("%d announcement links for review. Image/social/app-only offers and undated availability need manual checks.", len(links))
		}
		if e = s.Put(ctx, "health", name, row, false); e != nil {
			return e
		}
	}
	return nil
}

// Consolidate multiple reports and city scopes without merging different markets or products.
func groupSeasonal(rows []Row) []Row {
	groups := []Row{}
	byGroup := map[string]Row{}
	byItem := map[string]Row{}
	for _, r := range rows {
		key := str(r, "chain_id")
		if key == "" {
			key = chainName(str(r, "chain"))
		}
		key += "|" + str(r, "market")
		g := byGroup[key]
		if g == nil {
			g = Row{"chain_id": strings.Split(key, "|")[0], "chain": r["chain"], "market": r["market"], "cities": []string{}, "items": []Row{}}
			byGroup[key] = g
			groups = append(groups, g)
		}
		cities := g["cities"].([]string)
		found := false
		for _, c := range cities {
			if c == str(r, "city") {
				found = true
			}
		}
		if !found {
			g["cities"] = append(cities, str(r, "city"))
		}
		itemKey := key + "|" + chainName(str(r, "item"))
		item := byItem[itemKey]
		if item == nil {
			item = clone(r)
			item["references"] = []Row{}
			item["cities"] = []string{}
			byItem[itemKey] = item
			g["items"] = append(g["items"].([]Row), item)
		}
		itemCities := item["cities"].([]string)
		inCity := false
		for _, city := range itemCities {
			if city == str(r, "city") {
				inCity = true
			}
		}
		if !inCity {
			item["cities"] = append(itemCities, str(r, "city"))
		}
		refs := item["references"].([]Row)
		link, err := canonical(str(r, "url"))
		if err != nil {
			link = str(r, "url")
		}
		duplicate := false
		for _, ref := range refs {
			if str(ref, "url") == link {
				duplicate = true
			}
		}
		if !duplicate {
			item["references"] = append(refs, Row{"url": link, "date": r["checked"], "label": r["evidence"]})
		}
	}
	return groups
}
