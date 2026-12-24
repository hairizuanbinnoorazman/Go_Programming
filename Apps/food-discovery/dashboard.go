package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var fastFood = regexp.MustCompile(`(?i)\b(?:KFC|Kentucky Fried Chicken|McDonald'?s?|Burger King|4Fingers|Jinjja|Chic[- ]?A[- ]?Boo|Popeyes|Texas Chicken|Subway|MOS Burger|Long John Silver|A&W|Wendy'?s?|Marrybrown|Domino'?s?|Pizza Hut|Jollibee|Five Guys|Shake Shack|Wingstop|NeNe ?Chicken|KyoChon|Arnold'?s?|Canadian (?:2 For 1 )?Pizza|Pezzo|Fried Chicken Master|More Batter|CRAVE|Ordinary Burgers?|Stuff[’' ]?d|EPIK ?Kebabs)\b`)
var kinds = map[string]bool{"official_directory": true, "operator_statement": true, "muslim_owned_claim": true, "publisher_recommendation": true, "personal_acceptance": true}

func readRows(path string) ([]Row, error) {
	b, e := os.ReadFile(path)
	if e != nil {
		return nil, e
	}
	var rows []Row
	e = json.Unmarshal(b, &rows)
	return rows, e
}
func validateEvidence(r Row) error {
	for _, k := range []string{"name", "branch", "city", "kind", "claim", "url", "checked"} {
		if strings.TrimSpace(str(r, k)) == "" {
			return fmt.Errorf("evidence missing %s", k)
		}
	}
	if !kinds[str(r, "kind")] {
		return errors.New("unknown evidence kind")
	}
	switch str(r, "city") {
	case "Singapore", "Kuala Lumpur", "Penang", "Johor Bahru":
	default:
		return errors.New("unknown city")
	}
	if _, e := safeURL(str(r, "url")); e != nil {
		return e
	}
	_, e := parseTime(str(r, "checked"))
	return e
}
func importEvidence(ctx context.Context, s Store, path string) error {
	rows, e := readRows(path)
	if e != nil {
		return e
	}
	for _, r := range rows {
		if e = validateEvidence(r); e != nil {
			return e
		}
	}
	old, e := s.List(ctx, "evidence")
	if e != nil {
		return e
	}
	seen := map[string]bool{}
	signature := func(r Row) string { c := clone(r); delete(c, "id"); b, _ := json.Marshal(c); return id(string(b)) }
	for _, r := range old {
		seen[signature(r)] = true
	}
	for _, r := range rows {
		k := signature(r)
		if seen[k] {
			continue
		}
		r["id"] = k
		if e = s.Put(ctx, "evidence", k, r, true); e != nil {
			return e
		}
		seen[k] = true
	}
	return nil
}
func seasonalRecords(rows []Row, at time.Time) ([]Row, error) {
	today := at.In(time.FixedZone("SGT", 8*3600)).Format("2006-01-02")
	output := []Row{}
	for _, r := range rows {
		// Article headlines and broad promotion announcements are review leads.
		// Only extraction of a named product can promote an automatic record.
		if r["inactive"] == true {
			continue
		}
		if r["announcement"] == true && r["product_verified"] != true {
			continue
		}
		for _, k := range []string{"chain", "item", "city", "market", "reason", "url", "checked", "evidence"} {
			if str(r, k) == "" {
				return nil, fmt.Errorf("seasonal record missing %s", k)
			}
		}
		if str(r, "evidence") != "operator_announcement" && str(r, "evidence") != "publisher_report" {
			return nil, errors.New("expected explicit seasonal product evidence")
		}
		if _, e := safeURL(str(r, "url")); e != nil {
			return nil, e
		}
		if _, e := parseTime(str(r, "checked")); e != nil {
			return nil, e
		}
		start, end := str(r, "start"), str(r, "end")
		for _, date := range []string{start, end} {
			if date != "" {
				if _, e := time.Parse("2006-01-02", date); e != nil {
					return nil, e
				}
			}
		}
		if start != "" && end != "" && end < start {
			return nil, errors.New("seasonal end precedes start")
		}
		anchor := str(r, "announced")
		if anchor == "" {
			anchor = start
		}
		if anchor == "" {
			anchor = str(r, "checked")
		}
		observed, observedErr := parseTime(str(r, "last_observed"))
		currentListing := str(r, "managed_source") != "" && observedErr == nil && !observed.After(at) && at.Before(observed.Add(48*time.Hour))
		if date, err := parseTime(anchor); !currentListing && end == "" && err == nil && at.After(date.AddDate(0, 0, 60)) {
			continue
		}
		if end != "" && end < today {
			continue
		}
		r = clone(r)
		availability := "Availability needs checking"
		if start > today {
			availability = "Upcoming"
		} else if start != "" && end != "" {
			availability = "Within announced dates"
		}
		if str(r, "source_status") == "ERROR" {
			availability = "Source check failed; showing last observed listing"
		}
		r["availability"] = availability
		output = append(output, r)
	}
	return output, nil
}
func collect(ctx context.Context, s Store, root string) (Row, error) {
	data := Row{}
	for _, table := range []string{"leads", "outlets", "evidence", "health", "menus", "events", "seasonal", "ratings"} {
		rows, e := s.List(ctx, table)
		if e != nil {
			return nil, e
		}
		data[table] = rows
	}
	// Raw observations remain internal. Every public view and the full active
	// export share the same reviewed public-place eligibility scope.
	activeOutlets := []Row{}
	for _, outlet := range data["outlets"].([]Row) {
		if publicCatalogueOutlet(outlet) {
			activeOutlets = append(activeOutlets, outlet)
		}
	}
	data["outlets"] = activeOutlets
	restaurants, e := readRows(filepath.Join(root, "restaurants.json"))
	if e != nil {
		return nil, e
	}
	for _, r := range data["evidence"].([]Row) {
		exists := false
		for _, c := range restaurants {
			if str(c, "name") == str(r, "name") && str(c, "city") == str(r, "city") {
				exists = true
				break
			}
		}
		if exists {
			continue
		}
		restaurants = append(restaurants, Row{"name": r["name"], "city": r["city"], "address": r["branch"], "reason": "Saved operator evidence", "category": "Saved place", "status": strings.ReplaceAll(str(r, "kind"), "_", " "), "claim": r["claim"], "checked": r["checked"], "halal_eligible": r["halal_eligible"], "halal_evidence": r["halal_evidence"], "public_access": r["public_access"], "public_access_evidence": r["public_access_evidence"], "excluded_reason": r["excluded_reason"], "references": []Row{{"url": r["url"], "label": "Saved evidence", "date": r["checked"]}}})
	}
	reviewedCurated := []Row{}
	for _, restaurant := range restaurants {
		if publicCuratedRestaurant(restaurant) {
			reviewedCurated = append(reviewedCurated, restaurant)
		}
	}
	restaurants = reviewedCurated
	data["menus"], data["ratings"] = publicCatalogueEvidence(activeOutlets, data["menus"].([]Row), data["ratings"].([]Row), restaurants)
	for _, r := range data["outlets"].([]Row) {
		if str(r, "duplicate_of") != "" || str(r, "excluded_reason") != "" {
			continue
		}
		if str(r, "city") != "Singapore" {
			if expiry := str(r, "certificate_expires"); expiry != "" && expiry < regionalDay(time.Now()) {
				continue
			}
		}
		if fastFood.MatchString(str(r, "name")) {
			continue
		}
		label := "MUIS directory"
		if str(r, "source_kind") != "" {
			label = str(r, "source_kind")
		}
		reason := "Saved directory observation. Check the current outlet certificate; no opening date is established."
		claim := "Directory reference " + str(r, "number")
		if str(r, "city") != "Singapore" {
			reason = "Public directory observation with checked location. " + str(r, "geographic_scope") + ". No opening date is established."
			claim = str(r, "claim")
		}
		references := []Row{{"url": r["source"], "label": label, "date": r["last_seen"]}}
		if r["public_access"] == true && str(r, "public_access_evidence") != "" {
			if _, err := safeURL(str(r, "public_access_evidence")); err == nil {
				reason += " Official public-access information is linked in the references."
				references = append(references, Row{"url": r["public_access_evidence"], "label": "Official public-access information", "date": r["last_seen"]})
			}
		}
		restaurants = append(restaurants, Row{"name": r["name"], "city": r["city"], "address": r["address"], "outlet_key": r["key"], "alias_outlet_keys": r["alias_outlet_keys"], "brand": r["brand"], "establishment_type": r["establishment_type"], "reason": reason, "category": "Directory find", "status": "Directory observation", "claim": claim, "checked": r["last_seen"], "first_seen": r["first_seen"], "references": references})
	}
	filtered := []Row{}
	for _, r := range restaurants {
		exclude, ok := r["fast_food"].(bool)
		if !ok {
			exclude = fastFood.MatchString(str(r, "name"))
		}
		if exclude {
			continue
		}
		if _, ok := r["references"]; !ok {
			return nil, errors.New("restaurant missing references")
		}
		refs, _ := json.Marshal(r["references"])
		var references []Row
		if e = json.Unmarshal(refs, &references); e != nil {
			return nil, e
		}
		for _, ref := range references {
			if _, e := safeURL(str(ref, "url")); e != nil {
				return nil, e
			}
		}
		if e = validateOpening(r); e != nil {
			return nil, e
		}
		filtered = append(filtered, r)
	}
	rows, e := readRows(filepath.Join(root, "seasonal.json"))
	if e != nil {
		return nil, e
	}
	rows = mergeSeasonal(rows, data["seasonal"].([]Row))
	seasonal, e := seasonalRecords(rows, time.Now())
	if e != nil {
		return nil, e
	}
	if e = attachOpenings(filtered, root); e != nil {
		return nil, e
	}
	storedMenus := data["menus"].([]Row)
	attachMenus(filtered, storedMenus)
	attachRatings(filtered, data["ratings"].([]Row))
	menuSummaries := []Row{}
	dishCount := 0
	for _, m := range data["menus"].([]Row) {
		dishCount += len(rowSlice(m["items"]))
		menuSummaries = append(menuSummaries, menuSummary(m))
	}
	data["menus"] = menuSummaries
	data["menu_item_count"] = dishCount
	attachMapLinks(filtered)
	sortRestaurants(filtered, "opening")
	data["restaurants"] = filtered
	data["coverage"] = coverageReport(filtered)
	data["all_location_coverage"] = allLocationCoverage(data["outlets"].([]Row), filtered, storedMenus, data["ratings"].([]Row))
	data["seasonal"] = groupSeasonal(seasonal)
	sources, e := readFastFoodSources(root)
	if e != nil {
		return nil, e
	}
	chains := fastFoodRecords(sources, data["outlets"].([]Row), data["health"].([]Row), data["leads"].([]Row))
	data["seasonal"] = seasonalWatchlist(data["seasonal"].([]Row), chains)
	eligibleChains := []Row{}
	for _, chain := range chains {
		if chain["research_only"] != true {
			eligibleChains = append(eligibleChains, chain)
		}
	}
	chains = eligibleChains
	attachChainMenus(chains, storedMenus)
	for _, chain := range chains {
		outlets := asRows(chain["outlets"])
		attachRatings(outlets, data["ratings"].([]Row))
		chain["outlets"] = outlets
	}
	for _, chain := range chains {
		chain["seasonal_items"] = []Row{}
		for _, group := range data["seasonal"].([]Row) {
			if str(chain, "chain_id") == str(group, "chain_id") && str(chain, "market") == str(group, "market") {
				chain["seasonal_items"] = group["items"]
			}
		}
	}
	data["fast_food"] = chains
	data["pending_articles"] = len(data["leads"].([]Row))
	data["generated"] = now()
	eventRows, e := optionalRows(filepath.Join(root, "events.json"))
	if e != nil {
		return nil, e
	}
	byEventURL := map[string]Row{}
	for _, r := range append(eventRows, data["events"].([]Row)...) {
		if old := byEventURL[str(r, "url")]; old != nil {
			r = clone(r)
			r["references"] = append(asRows(old["references"]), asRows(r["references"])...)
		}
		byEventURL[str(r, "url")] = r
	}
	eventRows = []Row{}
	for _, r := range byEventURL {
		eventRows = append(eventRows, r)
	}
	data["events"] = upcomingEvents(eventRows, time.Now())
	return data, nil
}
func dashboard(data Row, root string) ([]byte, error) {
	template, e := os.ReadFile(filepath.Join(root, "template.html"))
	if e != nil {
		return nil, e
	}
	b, e := json.Marshal(data)
	if e != nil {
		return nil, e
	}
	return []byte(strings.Replace(string(template), "__DATA__", string(b), 1)), nil
}
func render(ctx context.Context, s Store, root, out string) error {
	data, e := collect(ctx, s, root)
	if e != nil {
		return e
	}
	b, e := dashboard(data, root)
	if e != nil {
		return e
	}
	if e = os.MkdirAll(out, 0755); e != nil {
		return e
	}
	if e = os.WriteFile(filepath.Join(out, "index.html"), b, 0644); e != nil {
		return e
	}
	b, e = json.MarshalIndent(data, "", "  ")
	if e != nil {
		return e
	}
	return os.WriteFile(filepath.Join(out, "digest.json"), b, 0644)
}

func publishAndRender(ctx context.Context, s Store, root, out string) (result error) {
	started := time.Now()
	defer func() { logPublicationUsage("publication_finished", started, result == nil) }()
	data, e := collect(ctx, s, root)
	if e != nil {
		return e
	}
	logPublicationUsage("publication_collected", started, true)
	if publisher, ok := s.(interface {
		PublishBrowse(context.Context, Row) error
	}); ok {
		if e = publisher.PublishBrowse(ctx, data); e != nil {
			return e
		}
	}
	// The full offline files are explicitly requested by local administrators;
	// scheduled jobs only publish queryable cards and the compressed export.
	if os.Getenv("FOOD_BUILD_OFFLINE_EXPORT") == "0" {
		return nil
	}
	if e = os.MkdirAll(out, 0755); e != nil {
		return e
	}
	b, e := dashboard(data, root)
	if e != nil {
		return e
	}
	if e = os.WriteFile(filepath.Join(out, "index.html"), b, 0644); e != nil {
		return e
	}
	b, e = json.MarshalIndent(data, "", "  ")
	if e != nil {
		return e
	}
	return os.WriteFile(filepath.Join(out, "digest.json"), b, 0644)
}
