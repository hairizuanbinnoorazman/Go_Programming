package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/andybalholm/cascadia"
	"golang.org/x/net/html"
)

var routineDeal = regexp.MustCompile(`(?i)\b(?:every|mondays?|tuesdays?|wednesdays?|thursdays?|fridays?|saturdays?|sundays?|weekdays?|voucher|coupon|cashback|discount|save)\b|\d+\s*%|\$\s*\d`)
var namedFood = regexp.MustCompile(`\b(?:[A-Z][A-Za-z’'&-]*\s+){1,5}(?:Chicken Sandwich|Soft Serve|Sundae|Burger|Chicken|Wings|Fries|Tenders)\b`)
var seasonalOccasion = regexp.MustCompile(`(?i)\bchristmas\b|\blunar new year\b|\bramadan\b`)

// Popeyes publishes these JSON records for its own JavaScript to render. Read
// the public data directly; never execute scripts or infer text from images.
func popeyesSeasonalFeed(body []byte, source FastFoodSource, at time.Time) ([]Row, error) {
	var feed struct {
		Data []Row `json:"data"`
	}
	if err := json.Unmarshal(body, &feed); err != nil {
		return nil, err
	}
	if feed.Data == nil {
		return nil, errors.New("operator feed has no data array")
	}
	result := []Row{}
	for _, offer := range feed.Data {
		title := strings.TrimSpace(str(offer, "title"))
		doc, err := html.Parse(bytes.NewBufferString(str(offer, "overview")))
		if err != nil {
			continue
		}
		detail := nodeText(doc)
		text := title + " " + detail
		if title == "" || len(title) > 220 || offerOnly.MatchString(title) || !foodWords.MatchString(text) || (!limitedFood.MatchString(text) && !seasonalOccasion.MatchString(text)) {
			continue
		}
		// minD/maxD are website visibility bounds, not product launch/end dates.
		visible := true
		for _, bound := range []string{"minD", "maxD"} {
			if value, ok := offer[bound].(float64); ok && value > 0 {
				if bound == "minD" && at.Unix() < int64(value) || bound == "maxD" && at.Unix() > int64(value) {
					visible = false
				}
			}
		}
		if !visible {
			continue
		}
		link := "https://popeyes.com.sg/offers#/" + fmt.Sprint(offer["_id"]) + "/" + str(offer, "seo")

		// Discover product names from the current record, never a stored list
		// of names. Routine deals remain review leads rather than products.
		if routineDeal.MatchString(title) {
			continue
		}
		names := namedFood.FindAllString(text, -1)
		seen := map[string]bool{}
		for _, name := range names {
			name = strings.TrimSpace(strings.TrimPrefix(name, "NEW "))
			if seen[name] {
				continue
			}
			seen[name] = true
			for _, city := range source.Cities {
				result = append(result, Row{"chain": source.Name, "chain_id": source.ID, "market": source.Market, "city": city, "item": name, "reason": "Named in the operator’s limited-time offer. Check the selected outlet and stock.", "url": link, "checked": at.UTC().Format(time.RFC3339), "announced": at.UTC().Format(time.RFC3339), "evidence": "operator_announcement", "announcement": true, "product_verified": true})
			}
		}
	}
	return result, nil
}

// These operators expose named products inside stable, scoped HTML cards. A
// limited-time category provides the seasonal evidence for all products in it.
func seasonalProductPage(body []byte, source FastFoodSource, at time.Time) ([]Row, error) {
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	result := []Row{}
	appendProduct := func(name, detail, kind string) {
		name = strings.TrimSpace(strings.TrimSuffix(name, "!"))
		if name == "" || len(name) > 160 || kind == "featured_menu" && !foodWords.MatchString(name) || offerOnly.MatchString(name) {
			return
		}
		for _, city := range source.Cities {
			result = append(result, Row{"chain": source.Name, "chain_id": source.ID, "market": source.Market, "city": city, "item": name, "reason": detail + " Check the selected outlet and ordering channel; no end date is supplied.", "url": source.ProductPage, "checked": at.UTC().Format(time.RFC3339), "announced": at.UTC().Format(time.RFC3339), "evidence": "operator_announcement", "kind": kind, "announcement": true, "product_verified": true})
		}
	}
	switch source.ID {
	case "crave":
		nodes, err := jsonLD(body)
		if err != nil {
			return nil, err
		}
		sections := 0
		for _, section := range nodes {
			if str(section, "@type") != "MenuSection" {
				continue
			}
			sections++
			if !limitedFood.MatchString(str(section, "name")) {
				continue
			}
			for _, item := range rowSlice(section["hasMenuItem"]) {
				appendProduct(str(item, "name"), "Listed in the operator’s current "+str(section, "name")+" category.", "seasonal")
			}
		}
		if sections == 0 {
			return nil, errors.New("structured menu sections missing; saved observations retained")
		}
	case "epik-kebabs":
		if cascadia.Query(doc, cascadia.MustCompile("section#category-section")) == nil {
			return nil, errors.New("limited-time category structure missing; saved products retained")
		}
		scoped := false
		for _, section := range cascadia.QueryAll(doc, cascadia.MustCompile("section#category-section")) {
			if !limitedFood.MatchString(selectText(section, "h2")) {
				continue
			}
			scoped = true
			for _, product := range cascadia.QueryAll(section, cascadia.MustCompile(".item-products")) {
				appendProduct(selectText(product, ".product__title"), "Listed in the operator’s Limited Time Menu. "+selectText(product, ".description"), "seasonal")
			}
		}
		if !scoped {
			return nil, errors.New("limited-time category heading missing; saved products retained")
		}
	case "jollibee":
		if cascadia.Query(doc, cascadia.MustCompile(".deal_wrapper")) == nil {
			return nil, errors.New("operator product-card structure missing; saved products retained")
		}
		for _, card := range cascadia.QueryAll(doc, cascadia.MustCompile(".deal_box")) {
			name := strings.TrimSpace(selectText(card, ".deal_text_wrapper b"))
			name = strings.TrimPrefix(strings.TrimPrefix(name, "Jollibee's "), "Jollibee’s ")
			appendProduct(name, "Currently featured on the operator’s promotions page. Limited-time status is not established.", "featured_menu")
		}
	default:
		return nil, errors.New("unsupported operator product page")
	}
	return result, nil
}

// A complete, successful source listing is authoritative for records managed by
// that source. Missing products retire; failures retain observations as stale.
func applySeasonalSnapshot(writes map[string]Row, source string, products []Row, at time.Time) {
	seen := map[string]bool{}
	for _, product := range products {
		r := clone(product)
		key := seasonalKey(r)
		if old := writes[key]; old != nil && old["inactive"] != true && str(old, "announced") != "" {
			r["announced"] = old["announced"]
		}
		r["managed_source"], r["last_observed"], r["source_status"], r["inactive"] = source, at.UTC().Format(time.RFC3339), "OK", false
		seen[key] = true
		writes[key] = r
	}
	for key, r := range writes {
		if str(r, "managed_source") == source && !seen[key] {
			retired := clone(r)
			retired["inactive"], retired["retired_at"], retired["source_status"] = true, at.UTC().Format(time.RFC3339), "OK"
			writes[key] = retired
		}
	}
}
func markSeasonalSourceFailure(writes map[string]Row, source string) {
	for key, r := range writes {
		if str(r, "managed_source") == source {
			stale := clone(r)
			stale["source_status"] = "ERROR"
			writes[key] = stale
		}
	}
}
