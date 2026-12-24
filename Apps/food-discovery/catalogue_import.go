package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

type CatalogueSnapshot struct {
	Outlets []Row `json:"outlets"`
	Menus   []Row `json:"menus"`
	Ratings []Row `json:"ratings"`
}

func knownCity(city string) bool {
	return city == "Singapore" || city == "Johor Bahru" || city == "Kuala Lumpur" || city == "Penang"
}

// Validate the complete snapshot and all references before the first write.
func importCatalogue(ctx context.Context, s Store, file string) error {
	b, e := os.ReadFile(file)
	if e != nil {
		return e
	}
	var snapshot CatalogueSnapshot
	if e = json.Unmarshal(b, &snapshot); e != nil {
		return e
	}
	existing, e := s.List(ctx, "outlets")
	if e != nil {
		return e
	}
	byKey := map[string]Row{}
	for _, r := range existing {
		byKey[str(r, "key")] = r
	}
	writes := map[string]map[string]Row{"outlets": {}, "menus": {}, "ratings": {}}
	for _, r := range snapshot.Outlets {
		key := str(r, "key")
		if key == "" || str(r, "name") == "" || str(r, "address") == "" || !knownCity(str(r, "city")) {
			return fmt.Errorf("invalid imported outlet identity")
		}
		if _, e = safeURL(str(r, "source")); e != nil {
			return e
		}
		if _, e = parseTime(str(r, "last_seen")); e != nil {
			return e
		}
		if old := byKey[key]; old != nil && (str(old, "city") != str(r, "city") || restaurantName(str(old, "name")) != restaurantName(str(r, "name")) || restaurantName(str(old, "address")) != restaurantName(str(r, "address"))) {
			return fmt.Errorf("outlet identity conflicts with existing record")
		}
		if writes["outlets"][key] != nil {
			return fmt.Errorf("duplicate imported outlet")
		}
		retainOutletReview(r, byKey[key])
		byKey[key] = r
		writes["outlets"][key] = r
	}
	for _, r := range snapshot.Menus {
		key := str(r, "id")
		items := asRows(r["items"])
		keys := asStrings(r["outlet_keys"])
		if key == "" || len(keys) == 0 || len(items) < 2 || len(items) > 500 || len(asStrings(r["names"])) == 0 || str(r, "source_kind") == "" {
			return fmt.Errorf("invalid imported menu identity or scope")
		}
		if str(r, "currency") != "SGD" && str(r, "currency") != "MYR" {
			return fmt.Errorf("menu currency must be explicit")
		}
		if _, e = safeURL(str(r, "url")); e != nil {
			return e
		}
		if _, e = parseTime(str(r, "fetched")); e != nil {
			return e
		}
		for _, k := range keys {
			outlet := byKey[k]
			if outlet == nil {
				return fmt.Errorf("menu refers to unknown outlet")
			}
			if !menuInCity(r, str(outlet, "city")) {
				return fmt.Errorf("menu currency/market does not match outlet")
			}
		}
		for _, item := range items {
			if len(strings.TrimSpace(str(item, "name"))) < 2 || len([]rune(str(item, "name"))) > 200 {
				return fmt.Errorf("invalid imported dish")
			}
			currency := str(item, "currency")
			if currency != str(r, "currency") {
				return fmt.Errorf("unsupported menu currency")
			}
		}
		if writes["menus"][key] != nil {
			return fmt.Errorf("duplicate imported menu")
		}
		writes["menus"][key] = r
	}
	for _, r := range snapshot.Ratings {
		key := str(r, "id")
		keys := asStrings(r["outlet_keys"])
		if key == "" || len(keys) == 0 {
			return fmt.Errorf("rating needs outlet identities")
		}
		if e = validateRating(r); e != nil {
			return e
		}
		for _, k := range keys {
			if byKey[k] == nil {
				return fmt.Errorf("rating refers to unknown outlet")
			}
			if str(r, "city") != str(byKey[k], "city") {
				return fmt.Errorf("rating market does not match outlet")
			}
		}
		if writes["ratings"][key] != nil {
			return fmt.Errorf("duplicate imported rating")
		}
		writes["ratings"][key] = r
	}
	for _, table := range []string{"outlets", "menus", "ratings"} {
		if len(writes[table]) > 0 {
			if e = writeCatalogueRows(ctx, s, table, writes[table]); e != nil {
				return e
			}
		}
	}
	return health(ctx, s, "Catalogue snapshot import", "OK", fmt.Sprintf("%d outlets, %d scoped menus and %d source-attributed ratings imported. All identities validated before writes.", len(snapshot.Outlets), len(snapshot.Menus), len(snapshot.Ratings)), now())
}

func menuInCity(menu Row, city string) bool {
	if !knownCity(city) {
		return true
	}
	if cities := asStrings(menu["cities"]); len(cities) > 0 {
		found := false
		for _, c := range cities {
			if c == city {
				found = true
			}
		}
		if !found {
			return false
		}
	}
	if c := str(menu, "city"); c != "" && c != city {
		return false
	}
	currency := str(menu, "currency")
	if city == "Singapore" && currency == "MYR" {
		return false
	}
	if city != "Singapore" && currency == "SGD" {
		return false
	}
	return true
}
