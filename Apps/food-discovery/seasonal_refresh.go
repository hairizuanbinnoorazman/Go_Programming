package main

import (
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/andybalholm/cascadia"
	"golang.org/x/net/html"
)

var limitedFood = regexp.MustCompile(`(?i)limited[ -]time|limited[ -]run|seasonal|festive|while stocks last`)
var offerOnly = regexp.MustCompile(`(?i)\b(voucher|coupon|cashback|promo code|merchandise|collectible)\b|\d+\s*%\s*off`)

func seasonalKey(r Row) string {
	return str(r, "chain_id") + "|" + str(r, "market") + "|" + str(r, "city") + "|" + chainName(str(r, "item")) + "|" + str(r, "url")
}
func mergeSeasonal(seed, saved []Row) []Row {
	rows := []Row{}
	index := map[string]int{}
	for _, r := range append(seed, saved...) {
		k := seasonalKey(r)
		if i, ok := index[k]; ok {
			rows[i] = r
		} else {
			index[k] = len(rows)
			rows = append(rows, r)
		}
	}
	return rows
}

// Only dated, explicitly limited food announcements are promoted. The headline is
// retained as an announcement rather than guessing product names or offer dates.
func seasonalAnnouncement(body []byte, link string, chain FastFoodSource, city string, at time.Time) (Row, bool) {
	doc, e := html.Parse(bytes.NewReader(body))
	if e != nil {
		return nil, false
	}
	title := selectText(doc, "h1")
	if title == "" {
		return nil, false
	}
	if len(title) > 220 || !matchesChain(title, chain) || !foodWords.MatchString(title) || offerOnly.MatchString(title) {
		return nil, false
	}
	content := cascadia.Query(doc, cascadia.MustCompile("article"))
	if content == nil {
		content = cascadia.Query(doc, cascadia.MustCompile("main"))
	}
	if content == nil {
		return nil, false
	}
	text := nodeText(content)
	// Publisher leads are scoped to a feed, but an article can discuss another
	// country. Require market evidence in the article before publishing it.
	marketWords := regexp.MustCompile(`(?i)\bsingapore\b|\bSGD\b|S\$`)
	if chain.Market == "Malaysia" {
		marketWords = regexp.MustCompile(`(?i)\bmalaysia\b|\bkuala lumpur\b|\bjohor\b|\bpenang\b|\bMYR\b|\bRM\s*\d`)
	}
	if !marketWords.MatchString(title + " " + text) {
		return nil, false
	}
	if !limitedFood.MatchString(text) {
		return nil, false
	}
	nodes, _ := jsonLD(body)
	published := ""
	for _, n := range nodes {
		if strings.Contains(fmt.Sprint(n["@type"]), "Article") && str(n, "datePublished") != "" {
			published = str(n, "datePublished")
			break
		}
	}
	date, e := parseTime(published)
	if e != nil || date.After(at) || date.Before(at.AddDate(0, 0, -60)) {
		return nil, false
	}
	return Row{"chain": chain.Name, "chain_id": chain.ID, "market": chain.Market, "city": city, "item": title, "reason": "Limited-time food announcement. Product participation and availability need checking at the selected outlet; dates are not confirmed by publication date.", "url": link, "checked": now(), "announced": date.Format(time.RFC3339), "evidence": "publisher_report", "announcement": true}, true
}

func refreshSeasonal(ctx context.Context, s Store, root string, hours float64) error {
	seeds, e := optionalRows(filepath.Join(root, "seasonal.json"))
	if e != nil {
		return e
	}
	saved, e := s.List(ctx, "seasonal")
	if e != nil {
		return e
	}
	rows := mergeSeasonal(seeds, saved)
	chains, e := readFastFoodSources(root)
	if e != nil {
		return e
	}
	leads, e := s.List(ctx, "leads")
	if e != nil {
		return e
	}
	healthRows, e := s.List(ctx, "health")
	if e != nil {
		return e
	}
	candidates := []Row{}
	for _, chain := range fastFoodRecords(chains, nil, healthRows, leads) {
		for _, a := range asRows(chain["announcements"]) {
			c := clone(a)
			c["chain_id"] = chain["chain_id"]
			c["market"] = chain["market"]
			candidates = append(candidates, c)
		}
	}
	f := newFetcher(s, hours)
	fetched := map[string][]byte{}
	failed := map[string]bool{}
	count, failures := 0, 0
	fetch := func(link string) []byte {
		if body, ok := fetched[link]; ok {
			return body
		}
		if failed[link] {
			return nil
		}
		bounded, cancel := context.WithTimeout(ctx, 6*time.Second)
		defer cancel()
		e := menuRobots(bounded, f, link)
		var body []byte
		if e == nil {
			body, _, _, e = f.cached(bounded, link)
		}
		if e != nil {
			failed[link] = true
			failures++
			return nil
		}
		fetched[link] = body
		return body
	}
	writes := map[string]Row{}
	for _, r := range rows {
		// The original date bounds unknown-end offers. Checking a page never extends it.
		if str(r, "announced") == "" {
			anchor := str(r, "start")
			if anchor == "" {
				anchor = str(r, "checked")
			}
			r = clone(r)
			r["announced"] = anchor
		}
		body := fetch(str(r, "url"))
		if body != nil {
			doc, _ := html.Parse(bytes.NewReader(body))
			content := cascadia.Query(doc, cascadia.MustCompile("article, main"))
			if content != nil && limitedFood.MatchString(nodeText(content)) {
				r = clone(r)
				r["source_checked"] = now()
				count++
			}
		}
		writes[seasonalKey(r)] = r
	}
	// Bound discovery work independently of accumulated feed history.
	attempted := 0
	for _, c := range candidates {
		if attempted >= 30 {
			break
		}
		for _, chain := range chains {
			if chain.ID != str(c, "chain_id") || chain.Market != str(c, "market") {
				continue
			}
			if !foodWords.MatchString(str(c, "title")) || offerOnly.MatchString(str(c, "title")) {
				continue
			}
			attempted++
			body := fetch(str(c, "url"))
			if body == nil {
				continue
			}
			for _, city := range chain.Cities {
				r, ok := seasonalAnnouncement(body, str(c, "url"), chain, city, time.Now())
				if !ok {
					continue
				}
				writes[seasonalKey(r)] = r
				count++
			}
		}
	}
	if e = writeCatalogueRows(ctx, s, "seasonal", writes); e != nil {
		return e
	}
	status := "OK"
	if failures > 0 {
		status = "PARTIAL"
	}
	return health(ctx, s, "Seasonal offer renewal", status, fmt.Sprintf("%d source checks/announcements accepted; %d unavailable pages. Confirmed ends expire automatically; unknown ends age out after 60 days from announcement. A recheck never extends availability.", count, failures), now())
}

func refreshDiscovery(ctx context.Context, s Store, root string) error {
	c, e := readConfig(filepath.Join(root, "sources.json"))
	if e != nil {
		return e
	}
	c.Queries = nil
	if e = refresh(ctx, s, c); e != nil {
		return e
	}
	if e = refreshSeasonal(ctx, s, root, c.Hours); e != nil {
		return e
	}
	return refreshEvents(ctx, s, root, c.Hours)
}
