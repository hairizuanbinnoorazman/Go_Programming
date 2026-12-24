package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// Full public snapshot, with certificate/address identity preserved. Food preparation
// businesses are kept out of the eating-out catalogue; access types remain explicit.
func directoryRows(body []byte, source, stamp string) (map[string]Row, error) {
	var input []Row
	if e := json.Unmarshal(body, &input); e != nil {
		return nil, e
	}
	if len(input) == 0 {
		return nil, errors.New("empty directory snapshot")
	}
	output := map[string]Row{}
	for _, r := range input {
		if str(r, "name") == "" || str(r, "address") == "" || str(r, "number") == "" {
			return nil, errors.New("directory record missing identity")
		}
		if str(r, "scheme") != "Eating Establishment" {
			continue
		}
		key := str(r, "number") + "|" + strings.ToLower(strings.TrimSpace(str(r, "address")))
		output[key] = Row{"key": key, "name": r["name"], "address": r["address"], "number": r["number"], "city": "Singapore", "establishment_type": r["type"], "scheme": r["scheme"], "source": source, "source_kind": "Community snapshot of MUIS directory", "first_seen": stamp, "last_seen": stamp}
	}
	return output, nil
}

func writeCatalogueRows(ctx context.Context, s Store, table string, rows map[string]Row) error {
	if batch, ok := s.(interface {
		PutRows(context.Context, string, map[string]Row) error
	}); ok {
		return batch.PutRows(ctx, table, rows)
	}
	for key, r := range rows {
		if e := s.Put(ctx, table, key, r, false); e != nil {
			return e
		}
	}
	return nil
}

func retainOutletReview(row, previous Row) {
	for _, field := range []string{"duplicate_of", "alias_outlet_keys", "identity_review", "excluded_reason", "exclusion_evidence", "public_access", "public_access_evidence"} {
		if _, supplied := row[field]; !supplied && previous[field] != nil {
			row[field] = previous[field]
		}
	}
}

func refreshDirectory(ctx context.Context, s Store, c Config) error {
	if c.DirectorySnapshot == "" {
		return nil
	}
	f := newFetcher(s, c.Hours)
	body, stamp, _, e := f.cached(ctx, c.DirectorySnapshot)
	var rows map[string]Row
	if e == nil {
		rows, e = directoryRows(body, c.DirectorySnapshot, stamp)
	}
	if e != nil {
		return health(ctx, s, "Singapore directory snapshot", "ERROR", e.Error()+". Saved outlets retained.", "")
	}
	previous, e := s.List(ctx, "outlets")
	if e != nil {
		return e
	}
	for _, old := range previous {
		if row := rows[str(old, "key")]; row != nil {
			retainOutletReview(row, old)
			if str(old, "first_seen") != "" {
				row["first_seen"] = old["first_seen"]
			}
		}
	}
	if e = writeCatalogueRows(ctx, s, "outlets", rows); e != nil {
		return e
	}
	return health(ctx, s, "Singapore directory snapshot", "OK", fmt.Sprintf("%d eating-establishment records imported. Community mirror; not a complete current certification guarantee. Catering and central kitchens excluded.", len(rows)), stamp)
}

var listedDish = regexp.MustCompile(`^\s*[-*]\s+(.+?)\s+[—–]\s+((?:S\$|SGD|\$)\s*\d[\d,.]*(?:\s*\+\+)?)(?:\s.*)?$`)

// Only explicit dish/price lines count as a menu. Placeholder prose never counts.
func publicMenuRows(places []Row, outlets []Row, stamp string) (map[string]Row, error) {
	byCert := map[string][]Row{}
	for _, o := range outlets {
		if str(o, "city") == "Singapore" {
			byCert[str(o, "number")] = append(byCert[str(o, "number")], o)
		}
	}
	menus := map[string]Row{}
	for _, p := range places {
		matched := byCert[str(p, "halalCert")]
		matchedBrand := []Row{}
		for _, outlet := range matched {
			if strings.ReplaceAll(chainName(str(outlet, "name")), " ", "") == "morebatter" && !strings.Contains(strings.ReplaceAll(chainName(str(p, "name")), " ", ""), "morebatter") {
				continue
			}
			matchedBrand = append(matchedBrand, outlet)
		}
		matched = matchedBrand
		if len(matched) == 0 {
			continue
		}
		source := str(p, "url")
		if _, e := safeURL(source); e != nil {
			return nil, e
		}
		items := []Row{}
		seen := map[string]bool{}
		for _, line := range strings.Split(str(p, "menu"), "\n") {
			match := listedDish.FindStringSubmatch(line)
			if match == nil {
				continue
			}
			name := strings.TrimSpace(match[1])
			key := restaurantName(name)
			if seen[key] || len([]rune(name)) > 200 || len(items) >= 500 {
				continue
			}
			seen[key] = true
			items = append(items, Row{"name": name, "price": match[2], "currency": "SGD", "url": source})
		}
		if len(items) == 0 {
			continue
		}
		names := []string{}
		keys := []string{}
		for _, o := range matched {
			names = append(names, str(o, "name"))
			keys = append(keys, str(o, "key"))
		}
		key := "public-menu-" + id(str(p, "id")+"|"+str(p, "halalCert"))
		menus[key] = Row{"id": key, "names": names, "outlet_keys": keys, "url": source, "currency": "SGD", "items": items, "fetched": stamp, "checked": stamp, "source_updated": p["updatedAt"], "source_kind": "Third-party menu listing", "price_note": "Published delivery/listing prices may differ from dine-in prices. Availability and the source's observation date need checking.", "partial": true}
	}
	return menus, nil
}

func refreshPublicMenus(ctx context.Context, s Store, c Config) error {
	if c.PublicMenuAPI == "" {
		return nil
	}
	outlets, e := s.List(ctx, "outlets")
	if e != nil {
		return e
	}
	f := newFetcher(s, c.Hours)
	next := c.PublicMenuAPI
	origin, e := safeURL(next)
	if e != nil {
		return e
	}
	seen := map[string]bool{}
	all := map[string]Row{}
	allPlaces := []Row{}
	placesCount := 0
	pages := 0
	for next != "" {
		u, e := safeURL(next)
		if e != nil || u.Host != origin.Host || u.Scheme != origin.Scheme || u.Path != origin.Path || seen[next] || pages >= 120 {
			return errors.New("invalid public menu pagination")
		}
		seen[next] = true
		body, stamp, _, e := f.cached(ctx, next)
		var page struct {
			Places []Row   `json:"places"`
			Next   *string `json:"next"`
			Total  int     `json:"total"`
		}
		if e == nil {
			e = json.Unmarshal(body, &page)
		}
		if e == nil && page.Places == nil {
			e = errors.New("public menu API missing places")
		}
		if e != nil {
			return health(ctx, s, "Public menu catalogue", "ERROR", e.Error()+". Existing menus retained.", "")
		}
		rows, e := publicMenuRows(page.Places, outlets, stamp)
		if e != nil {
			return e
		}
		for key, row := range rows {
			all[key] = row
		}
		allPlaces = append(allPlaces, page.Places...)
		placesCount += len(page.Places)
		pages++
		next = ""
		if page.Next != nil {
			ref, e := url.Parse(*page.Next)
			if e != nil {
				return e
			}
			next = origin.ResolveReference(ref).String()
		}
	}
	if e = writeCatalogueRows(ctx, s, "menus", all); e != nil {
		return e
	}
	if e = refreshPhotoMenus(ctx, s, allPlaces, outlets, all); e != nil {
		return e
	}
	return health(ctx, s, "Public menu catalogue", "PARTIAL", fmt.Sprintf("%d pages, %d source places, %d certificate-matched menus. Only explicit dish/price lines imported; not every source place has a menu.", pages, placesCount, len(all)), now())
}

func coverageReport(restaurants []Row) Row {
	covered := 0
	priced := 0
	byCity := map[string]Row{}
	for _, r := range restaurants {
		city := str(r, "city")
		if byCity[city] == nil {
			byCity[city] = Row{"total": 0, "with_menus": 0}
		}
		c := byCity[city]
		c["total"] = c["total"].(int) + 1
		items := rowSlice(r["menu_items"])
		if len(items) > 0 {
			covered++
			c["with_menus"] = c["with_menus"].(int) + 1
		}
		for _, item := range items {
			if str(item, "price") != "" {
				priced++
				break
			}
		}
	}
	total := len(restaurants)
	percent := 0.0
	if total > 0 {
		percent = 100 * float64(covered) / float64(total)
	}
	need := (total*80+99)/100 - covered
	if need < 0 {
		need = 0
	}
	return Row{"total": total, "with_menus": covered, "with_prices": priced, "percent": percent, "target_percent": 80, "additional_outlets_needed": need, "by_city": byCity}
}
