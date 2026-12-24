package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The directory's public map feed contains certificate/address identities and
// coordinates. Its menu_items count is a certificate portfolio, not a menu.
func regionalListingRows(body []byte, source, city string, at time.Time) (map[string]Row, error) {
	var listings []Row
	if e := json.Unmarshal(body, &listings); e != nil {
		return nil, e
	}
	if len(listings) == 0 {
		return nil, fmt.Errorf("empty regional listing feed")
	}
	rows := map[string]Row{}
	for _, listing := range listings {
		name := str(listing, "name")
		if i := strings.LastIndex(name, ", ("); i >= 0 {
			name = name[:i]
		}
		address, number := str(listing, "address"), str(listing, "comp_code")
		lat, ok1 := numeric(listing["lat"])
		lon, ok2 := numeric(listing["lng"])
		expiry, err := time.Parse("02/01/2006", str(listing, "expiry"))
		if name == "" || address == "" || number == "" || !ok1 || !ok2 || err != nil {
			return nil, fmt.Errorf("regional listing missing valid identity, coordinates or certificate expiry")
		}
		if internalPremise.MatchString(name) || !regionalGeo(city, address, lat, lon) || expiry.Format("2006-01-02") < regionalDay(at) {
			continue
		}
		key := "my|" + city + "|" + id(number+"|"+regionalIdentity(address))
		rows[key] = Row{"key": key, "name": name, "city": city, "address": address, "number": number, "latitude": lat, "longitude": lon, "brand": listing["brand"], "source": source, "source_kind": "Independent mirror of JAKIM directory (CariMakanHalal)", "certificate_expires": expiry.Format("2006-01-02"), "certification_url": "https://www.halal.gov.my/directory/slm_viewdetail.php?comp_code=" + number, "first_seen": at.Format(time.RFC3339), "last_seen": at.Format(time.RFC3339), "claim": "Certification reported by an independent JAKIM mirror; confirm current certificate with JAKIM."}
	}
	return rows, nil
}

func refreshRegionalListings(ctx context.Context, s Store, f *Fetcher, source Row, existing []Row) error {
	city, page := str(source, "city"), str(source, "listings_url")
	name := "Regional discovery · " + city
	bounded, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	e := menuRobots(bounded, f, page)
	var body []byte
	if e == nil {
		body, _, _, e = f.cached(bounded, page)
	}
	var rows map[string]Row
	if e == nil {
		rows, e = regionalListingRows(body, page, city, time.Now())
	}
	if e != nil {
		return health(ctx, s, name, "ERROR", e.Error()+". Saved outlets retained.", "")
	}
	// Keep existing names and provenance on stable certificate/address identities.
	for _, prior := range existing {
		if row := rows[str(prior, "key")]; row != nil {
			row["name"], row["source"], row["first_seen"] = prior["name"], prior["source"], prior["first_seen"]
			row["address"] = prior["address"]
			for _, field := range []string{"duplicate_of", "alias_outlet_keys", "identity_review", "excluded_reason", "exclusion_evidence", "public_access", "public_access_evidence"} {
				if value, present := prior[field]; present {
					row[field] = value
				}
			}
		}
	}
	if e = writeCatalogueRows(ctx, s, "outlets", rows); e != nil {
		return e
	}
	target := 1000
	if n, ok := numeric(source["target"]); ok && n >= 0 {
		target = int(n)
	}
	current := regionalPublicCount(city, existing, rows)
	status := "OK"
	if current < target {
		status = "PARTIAL"
	}
	return health(ctx, s, name, status, fmt.Sprintf("%d geographically checked current outlets in this feed; %d eligible public city outlets across saved sources, target %d, shortfall %d. Scope: %s. Certificate portfolios and cuisine suggestions are not menus. Reviewed exclusions/duplicates remain excluded and saved observations retained.", len(rows), current, target, max(0, target-current), str(source, "scope")), now())
}

func parseHHWTRegionalOutlet(body []byte, link, city string, at time.Time) (Row, error) {
	var response Row
	if err := json.Unmarshal(body, &response); err != nil {
		return nil, err
	}
	node := object(response["data"])
	name, address := str(node, "name"), str(node, "address")
	lat, ok1 := numeric(node["latitude"])
	lon, ok2 := numeric(node["longitude"])
	if name == "" || len(address) < 8 || internalPremise.MatchString(name) || node["is_business_closed"] == true || !ok1 || !ok2 || !regionalGeo(city, address, lat, lon) {
		return nil, nil
	}
	labels := []string{}
	for _, status := range asRows(node["dietary_status"]) {
		label := str(status, "name")
		if strings.Contains(strings.ToLower(label), "alcohol") {
			return nil, nil
		}
		switch label {
		case "Halal certified", "Halal ingredients used", "Muslim owned", "Muslim friendly", "Halal certified kitchen":
			labels = append(labels, label)
		}
	}
	if len(labels) == 0 {
		return nil, nil
	}
	return Row{"key": "my|" + city + "|hhwt|" + id(link), "name": name, "city": city, "address": address, "latitude": lat, "longitude": lon, "source": link, "source_kind": "Publisher halal-status claim (Have Halal Will Travel)", "claim": "HHWT publisher labels: " + strings.Join(labels, ", ") + ". Publisher claim only; current halal certification has not been independently verified. Confirm suitability with the restaurant.", "halal_basis": strings.Join(labels, "; "), "first_seen": at.Format(time.RFC3339), "last_seen": at.Format(time.RFC3339), "publisher_updated": node["updated_at"], "operator_reference": node["website"], "google_place_id": node["place_id_google"]}, nil
}

func refreshHHWTRegional(ctx context.Context, s Store, f *Fetcher, source Row, existing []Row) error {
	city := str(source, "city")
	name := "Regional discovery · HHWT · " + city
	bounded, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	prior, err := s.Get(ctx, "health", name)
	if err != nil && !errors.Is(err, errMissing) {
		return err
	}
	cursor := str(prior, "discovery_cursor")
	lastFetch := time.Time{}
	get := func(link string) ([]byte, error) {
		if wait := time.Until(lastFetch.Add(time.Second)); wait > 0 {
			timer := time.NewTimer(wait)
			defer timer.Stop()
			select {
			case <-bounded.Done():
				return nil, bounded.Err()
			case <-timer.C:
			}
		}
		lastFetch = time.Now()
		if e := menuRobots(bounded, f, link); e != nil {
			return nil, e
		}
		body, _, _, e := f.cached(bounded, link)
		return body, e
	}
	base, err := safeURL(str(source, "listings_url"))
	if err != nil {
		return err
	}
	byURL := map[string]Row{}
	for _, r := range existing {
		byURL[str(r, "source")] = r
	}
	candidates := []string{}
	pages := 1
	failed := 0
	for page := 1; page <= pages && page <= 20 && bounded.Err() == nil; page++ {
		query := base.Query()
		query.Set("page", strconv.Itoa(page))
		base.RawQuery = query.Encode()
		body, e := get(base.String())
		if e != nil {
			failed++
			break
		}
		var response Row
		if e = json.Unmarshal(body, &response); e != nil {
			failed++
			break
		}
		if count, ok := numeric(response["page_count"]); ok {
			pages = int(count)
		}
		for _, venue := range asRows(response["venues"]) {
			slug := str(venue, "slug")
			if slug == "" || venue["is_business_closed"] == true {
				continue
			}
			link := "https://www.havehalalwilltravel.com/halal-restaurants/detail/" + url.PathEscape(slug)
			if byURL[link] == nil && str(object(source["skip_urls"]), link) == "" {
				candidates = append(candidates, link)
			}
		}
	}
	sort.Slice(candidates, func(i, j int) bool { return id(candidates[i]) < id(candidates[j]) })
	if len(candidates) > 0 && id(candidates[len(candidates)-1]) <= cursor {
		cursor = ""
	}
	writes := map[string]Row{}
	checked, duplicates := 0, 0
	for _, link := range candidates {
		if checked >= 14 || bounded.Err() != nil {
			break
		}
		if id(link) <= cursor {
			continue
		}
		checked++
		cursor = id(link)
		slug := strings.TrimPrefix(link, "https://www.havehalalwilltravel.com/halal-restaurants/detail/")
		body, e := get("https://hhwt-admin.havehalalwilltravel.com/api/tribes/venue-detail/?venue_slug=" + url.QueryEscape(slug))
		if e != nil {
			failed++
			continue
		}
		r, e := parseHHWTRegionalOutlet(body, link, city, time.Now())
		if e != nil {
			failed++
			continue
		}
		if r == nil {
			continue
		}
		duplicate := false
		for _, old := range existing {
			if regionalSameBranch(r, old) {
				duplicate = true
				break
			}
		}
		for _, old := range writes {
			if regionalSameBranch(r, old) {
				duplicate = true
				break
			}
		}
		if duplicate {
			duplicates++
			continue
		}
		writes[str(r, "key")] = r
	}
	if err = writeCatalogueRows(ctx, s, "outlets", writes); err != nil {
		return err
	}
	status := "OK"
	if failed > 0 {
		status = "PARTIAL"
	}
	return s.Put(ctx, "health", name, Row{"source": name, "status": status, "checked": now(), "success": now(), "discovery_cursor": cursor, "detail": fmt.Sprintf("%d public-list candidates; %d detail profiles checked, %d saved, %d duplicate matches, %d unavailable. Explicit suitable HHWT dietary-status labels required; blank, vegetarian-only, alcohol-labelled and closed entries excluded. Publisher certification claims are not independently verified.", len(candidates), checked, len(writes), duplicates, failed)}, false)
}

func regionalPublicCount(city string, existing []Row, newRows map[string]Row) int {
	merged := map[string]Row{}
	for _, r := range existing {
		merged[str(r, "key")] = r
	}
	for key, r := range newRows {
		merged[key] = r
	}
	seen := map[string]bool{}
	for _, r := range merged {
		if str(r, "city") == city && publicCatalogueOutlet(r) {
			seen[chainName(str(r, "name"))+"|"+chainName(str(r, "address"))] = true
		}
	}
	return len(seen)
}
