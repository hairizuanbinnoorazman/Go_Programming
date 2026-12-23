package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// Validate the complete snapshot before publishing any of its menu records.
// Outlet keys must already exist: collection cannot invent a restaurant identity.
func importMenus(ctx context.Context, s Store, path string) error {
	rows, e := readRows(path)
	if e != nil {
		return e
	}
	outlets, e := s.List(ctx, "outlets")
	if e != nil {
		return e
	}
	known := map[string]bool{}
	for _, outlet := range outlets {
		known[str(outlet, "key")] = true
	}
	writes := map[string]Row{}
	for _, r := range rows {
		key := str(r, "id")
		if key == "" || writes[key] != nil || len(asStrings(r["names"])) == 0 || len(asStrings(r["outlet_keys"])) == 0 || str(r, "source_kind") == "" {
			return errors.New("menu snapshot missing identity or source")
		}
		if _, e = safeURL(str(r, "url")); e != nil {
			return e
		}
		if _, e = parseTime(str(r, "checked")); e != nil {
			return e
		}
		for _, outletKey := range asStrings(r["outlet_keys"]) {
			if !known[outletKey] {
				return errors.New("menu snapshot references an unknown outlet")
			}
		}
		items := asRows(r["items"])
		if len(items) == 0 || len(items) > 500 {
			return errors.New("menu snapshot needs between 1 and 500 dishes")
		}
		if strings.Contains(str(r, "source_kind"), "OCR") {
			if len(items) < 2 || r["partial"] != true {
				return errors.New("OCR snapshot requires at least two dishes and a partial flag")
			}
			if _, e = safeURL(str(r, "photo_url")); e != nil {
				return e
			}
		}
		for _, item := range items {
			if strings.TrimSpace(str(item, "name")) == "" || len([]rune(str(item, "name"))) > 200 || str(item, "currency") == "" {
				return errors.New("invalid menu item")
			}
			if _, e = safeURL(str(item, "url")); e != nil {
				return e
			}
		}
		writes[key] = r
	}
	if e = writeCatalogueRows(ctx, s, "menus", writes); e != nil {
		return e
	}
	return health(ctx, s, "Reviewed menu evidence import", "PARTIAL", fmt.Sprintf("%d reviewed menu sources imported for existing outlets. Menus remain partial; check source dates and current availability.", len(writes)), now())
}
