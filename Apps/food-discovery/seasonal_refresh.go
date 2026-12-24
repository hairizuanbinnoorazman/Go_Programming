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
var offerOnly = regexp.MustCompile(`(?i)\b(vouchers?|coupons?|cashback|promo codes?|merchandise|collectibles?)\b|\d+\s*%\s*off`)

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
	healthRows, e := s.List(ctx, "health")
	if e != nil {
		return e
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
		writes[seasonalKey(r)] = r
	}
	// Legacy/manual observations are never discovery queries. Surface a failed
	// registered source check without fetching old product/article URLs again.
	for _, h := range healthRows {
		for _, check := range rowSlice(h["source_checks"]) {
			if str(check, "status") != "ERROR" {
				continue
			}
			for key, r := range writes {
				if str(r, "url") == str(check, "url") {
					stale := clone(r)
					stale["source_status"] = "ERROR"
					writes[key] = stale
				}
			}
		}
	}
	for _, chain := range chains {
		if chain.ProductPage == "" {
			continue
		}
		body := fetch(chain.ProductPage)
		status, detail := "ERROR", "Product page unavailable; saved observations retained."
		if body != nil {
			products, err := seasonalProductPage(body, chain, time.Now())
			if err != nil {
				failures++
				detail = err.Error()
			} else {
				status = "OK"
				if len(products) == 0 {
					status = "GAP"
				}
				detail = fmt.Sprintf("%d named products read from the operator’s scoped menu cards.", len(products))
				applySeasonalSnapshot(writes, chain.ID+"|"+chain.Market+"|"+chain.ProductPage, products, time.Now())
				count += len(products)
			}
		}
		if status == "ERROR" {
			markSeasonalSourceFailure(writes, chain.ID+"|"+chain.Market+"|"+chain.ProductPage)
		}
		if err := health(ctx, s, "Product page · "+chain.ID+" · "+chain.Market, status, detail, now()); err != nil {
			return err
		}
	}
	for _, chain := range chains {
		if chain.SeasonalFeed == "" {
			continue
		}
		body := fetch(chain.SeasonalFeed)
		status, detail := "ERROR", "Operator seasonal feed could not be fetched; saved observations retained."
		if body != nil {
			observed, err := popeyesSeasonalFeed(body, chain, time.Now())
			if err != nil {
				failures++
				detail = err.Error()
			} else {
				status = "OK"
				if len(observed) == 0 {
					status = "GAP"
				}
				detail = fmt.Sprintf("%d explicit seasonal operator announcements read from the public website data feed. No AI session is involved.", len(observed))
				applySeasonalSnapshot(writes, chain.ID+"|"+chain.Market+"|"+chain.SeasonalFeed, observed, time.Now())
				count += len(observed)
			}
		}
		if status == "ERROR" {
			markSeasonalSourceFailure(writes, chain.ID+"|"+chain.Market+"|"+chain.SeasonalFeed)
		}
		if err := health(ctx, s, "Seasonal feed · "+chain.ID+" · "+chain.Market, status, detail, now()); err != nil {
			return err
		}
	}
	if e = writeCatalogueRows(ctx, s, "seasonal", writes); e != nil {
		return e
	}
	status := "OK"
	if failures > 0 {
		status = "PARTIAL"
	}
	return health(ctx, s, "Seasonal offer renewal", status, fmt.Sprintf("%d named products observed from current registered listings; %d unavailable pages. Successful complete listings retire disappeared products. Source failures retain stale observations. Unmanaged observations with unknown ends age out after 60 days.", count, failures), now())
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
	if e = refreshFastFood(ctx, s, root, c.Hours); e != nil {
		return e
	}
	if e = refreshSeasonal(ctx, s, root, c.Hours); e != nil {
		return e
	}
	return refreshEvents(ctx, s, root, c.Hours)
}
