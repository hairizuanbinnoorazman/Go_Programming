package main

import (
	"net/url"
	"strings"
)

func attachMapLinks(restaurants []Row) {
	for _, r := range restaurants {
		address := str(r, "address")
		known := address != ""
		lower := strings.ToLower(address)
		for _, hint := range []string{"to confirm", "confirm the specific", "brand variant only", "brand scope"} {
			if strings.Contains(lower, hint) {
				known = false
			}
		}
		if override, ok := r["address_confirmed"].(bool); ok {
			known = override
		}
		parts := []string{str(r, "name")}
		if known {
			parts = append(parts, address)
		}
		parts = append(parts, str(r, "city"))
		query := url.Values{"api": {"1"}, "query": {strings.Join(parts, ", ")}}
		if placeID := str(r, "maps_place_id"); placeID != "" {
			query.Set("query_place_id", placeID)
		}
		r["maps_url"] = "https://www.google.com/maps/search/?" + query.Encode()
		r["address_known"] = known
		label := "Find on Google Maps"
		if known {
			label = "View address on Google Maps"
		}
		r["maps_label"] = label
	}
}
