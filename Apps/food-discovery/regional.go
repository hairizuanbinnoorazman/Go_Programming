package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"net/url"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/andybalholm/cascadia"
	"golang.org/x/net/html"
)

var internalPremise = regexp.MustCompile(`(?i)\b(?:central kitchen|butchery|hospital|dietetics|food services department|processing|manufacturing|production|warehouse|katering|catering|kilang|dapur berpusat|staff cafeteria|main kitchen|cold kitchen|hot kitchen|pastry|beverage counter|banquet|butcher|in room dining|room service|western kitchen|chinese kitchen|malay kitchen|commissary|dapur utama|dapur hotel|pastri|butler pantry|all day dining kitchen|jabatan dietetik dan sajian|co[- ]workers restaurant|rejimen kor polis tentera|ultra clean technology|renesas electronics|benchmark electronics|osram opto semiconductors|tf amd microelectronics|western digital \(sandisk|micron memory malaysia|jabil circuit|kantin sekolah|kantin srab|dewan selera maktab|universiti teknologi malaysia|university (?:of )?malaya|universiti malaya|ucsi university|international islamic university|universiti islam antarabangsa)\b`)
var jbArea = regexp.MustCompile(`(?i)johor bah?ru|johor bharu|iskandar puteri|nusajaya|skudai|masai|gelang patah|ulu tiram|pasir gudang`)
var klAddress = regexp.MustCompile(`(?i)kuala lumpur|\b(?:5\d{4}|60000)\b`)
var nonKL = regexp.MustCompile(`(?i)\b(?:selangor|putrajaya|petaling jaya|subang jaya|kajang|puchong|shah alam|bangi|cyberjaya)\b`)
var pgAddress = regexp.MustCompile(`(?i)pulau pinang|penang|\b1[0-4]\d{3}\b`)

func regionalDay(at time.Time) string {
	return at.In(time.FixedZone("SGT", 8*3600)).Format("2006-01-02")
}

func regionalGeo(city, address string, lat, lon float64) bool {
	switch city {
	case "Johor Bahru":
		return jbArea.MatchString(address) && !regexp.MustCompile(`(?i)\b(?:kulai|senai|pontian|mersing|muar|batu pahat|kluang)\b`).MatchString(address) && lat >= 1.35 && lat <= 1.75 && lon >= 103.45 && lon <= 104.02
	case "Kuala Lumpur":
		return klAddress.MatchString(address) && !nonKL.MatchString(address) && lat >= 3.03 && lat <= 3.30 && lon >= 101.60 && lon <= 101.80
	case "Penang":
		return pgAddress.MatchString(address) && !regexp.MustCompile(`(?i)(?:^|,)\s*(?:kedah|perak|selangor)(?:\s+darul\s+\w+)?(?:\s*,?\s*malaysia)?\s*$`).MatchString(address) && lat >= 4.99 && lat <= 5.61 && lon >= 100.13 && lon <= 100.63
	}
	return false
}
func object(v any) Row {
	if r, ok := v.(map[string]any); ok {
		return Row(r)
	}
	if r, ok := v.(Row); ok {
		return r
	}
	return Row{}
}
func parseRegionalOutlet(body []byte, link, city string, at time.Time) (Row, error) {
	nodes, e := jsonLD(body)
	if e != nil {
		return nil, e
	}
	for _, node := range nodes {
		if str(node, "@type") != "Restaurant" {
			continue
		}
		name := str(node, "name")
		address := str(object(node["address"]), "streetAddress")
		geo := object(node["geo"])
		lat, ok1 := numeric(geo["latitude"])
		lon, ok2 := numeric(geo["longitude"])
		if name == "" || internalPremise.MatchString(name) || !ok1 || !ok2 || !regionalGeo(city, address, lat, lon) {
			continue
		}
		cert := object(node["hasCertification"])
		number := str(cert, "certificationIdentification")
		expiry := str(cert, "expires")
		if number == "" || expiry != "" && expiry < regionalDay(at) {
			continue
		}
		key := "my|" + city + "|" + id(number+"|"+regionalIdentity(address))
		scope := "Kuala Lumpur city"
		if city == "Johor Bahru" {
			scope = "Johor Bahru district / metropolitan area"
		}
		if city == "Penang" {
			scope = "Penang state (island and mainland)"
		}
		return Row{"key": key, "name": name, "city": city, "address": address, "number": number, "latitude": lat, "longitude": lon, "brand": object(node["brand"])["name"], "source": link, "source_kind": "Independent mirror of JAKIM directory (CariMakanHalal)", "certification_url": cert["url"], "certificate_expires": expiry, "first_seen": at.Format(time.RFC3339), "last_seen": at.Format(time.RFC3339), "geographic_scope": scope, "claim": "Certification reported by an independent JAKIM mirror; confirm current certificate with JAKIM."}, nil
	}
	return nil, nil
}
func regionalLinks(body []byte, page string) ([]Row, error) {
	doc, e := html.Parse(bytes.NewReader(body))
	if e != nil {
		return nil, e
	}
	origin, e := safeURL(page)
	if e != nil {
		return nil, e
	}
	rows := []Row{}
	seen := map[string]bool{}
	for _, a := range cascadia.QueryAll(doc, cascadia.MustCompile(`li a[href^="/restoran/"]`)) {
		name := nodeText(a)
		if internalPremise.MatchString(name) {
			continue
		}
		for _, attr := range a.Attr {
			if attr.Key != "href" {
				continue
			}
			ref, e := url.Parse(attr.Val)
			if e != nil {
				continue
			}
			u := origin.ResolveReference(ref)
			if u.Host != origin.Host || seen[u.String()] {
				continue
			}
			seen[u.String()] = true
			rows = append(rows, Row{"name": name, "url": u.String()})
		}
	}
	sort.Slice(rows, func(i, j int) bool { return id(str(rows[i], "url")) < id(str(rows[j], "url")) })
	return rows, nil
}
func refreshRegional(ctx context.Context, s Store, root string) error {
	sources, e := readRows(filepath.Join(root, "discovery-sources.json"))
	if e != nil {
		return e
	}
	existing, e := s.List(ctx, "outlets")
	if e != nil {
		return e
	}
	f := newFetcher(s, 24)
	geoBudget, stopGeo := context.WithTimeout(ctx, 3*time.Minute)
	defer stopGeo()
	publisherCount := 0
	for _, source := range sources {
		if str(source, "provider") != "" {
			publisherCount++
		}
	}
	rotation, err := s.Get(ctx, "health", "Regional publisher rotation")
	if err != nil && !errors.Is(err, errMissing) {
		return err
	}
	selected := 0
	if n, ok := numeric(rotation["next_source_index"]); ok && publisherCount > 0 && n >= 0 {
		selected = int(n) % publisherCount
	}
	publisherIndex := -1
	for _, source := range sources {
		if geoBudget.Err() != nil {
			break
		}
		if str(source, "provider") != "" {
			publisherIndex++
			if publisherIndex != selected {
				continue
			}
		}

		city := str(source, "city")
		if city == "Singapore" || !knownCity(city) {
			return fmt.Errorf("invalid regional discovery city")
		}
		page := str(source, "url")
		name := "Regional discovery · " + city
		if str(source, "provider") == "HHWT" {
			if e = refreshHHWTRegional(geoBudget, s, f, source, existing); e != nil {
				if geoBudget.Err() != nil && ctx.Err() == nil {
					break
				}
				return e
			}
			continue
		}
		if str(source, "provider") == "Foodyas" {
			if e = refreshPublisherRegional(geoBudget, s, f, source, existing); e != nil {
				if geoBudget.Err() != nil && ctx.Err() == nil {
					break
				}
				return e
			}
			continue
		}
		if str(source, "listings_url") != "" {
			if e = refreshRegionalListings(geoBudget, s, f, source, existing); e != nil {
				if geoBudget.Err() != nil && ctx.Err() == nil {
					break
				}
				return e
			}
			if e = refreshReviewedRegionalBrochures(geoBudget, s, f, source, existing); e != nil {
				if geoBudget.Err() != nil && ctx.Err() == nil {
					break
				}
				return e
			}
			continue
		}
		priorHealth, err := s.Get(ctx, "health", name)
		if err != nil && !errors.Is(err, errMissing) {
			return err
		}
		cursor := str(priorHealth, "discovery_cursor")
		nextCursor := cursor
		bounded, cancel := context.WithTimeout(geoBudget, 10*time.Second)
		e = menuRobots(bounded, f, page)
		var body []byte
		if e == nil {
			body, _, _, e = f.cached(bounded, page)
		}
		cancel()
		if e != nil {
			if e = health(ctx, s, name, "ERROR", e.Error()+". Saved outlets retained.", ""); e != nil {
				return e
			}
			continue
		}
		links, e := regionalLinks(body, page)
		if e != nil {
			return e
		}
		byURL := map[string]Row{}
		known := []Row{}
		active := 0
		for _, r := range existing {
			if str(r, "city") != city {
				continue
			}
			byURL[str(r, "source")] = r
			known = append(known, r)
			if publicCatalogueOutlet(r) {
				active++
			}
		}
		sort.Slice(known, func(i, j int) bool { return str(known[i], "last_seen") < str(known[j], "last_seen") })
		queue := []Row{}
		target := 1000
		if value, ok := numeric(source["target"]); ok {
			target = int(value)
		}
		newLimit := 30
		if active >= target {
			newLimit = 3
		}
		for pass := 0; pass < 2 && len(queue) == 0; pass++ {
			for _, r := range links {
				if byURL[str(r, "url")] == nil && id(str(r, "url")) > cursor {
					candidate := clone(r)
					candidate["new_candidate"] = true
					queue = append(queue, candidate)
					if len(queue) >= newLimit {
						break
					}
				}
			}
			if len(queue) == 0 {
				cursor = ""
				nextCursor = ""
			}
		}
		for _, r := range known {
			queue = append(queue, Row{"url": r["source"]})
		}
		writes := map[string]Row{}
		failed, checked := 0, 0
		for _, candidate := range queue {
			if checked >= 30 || geoBudget.Err() != nil {
				break
			}
			link := str(candidate, "url")
			if !strings.HasPrefix(link, "https://carimakanhalal.com/restoran/") {
				continue
			}
			checked++
			if isNew, _ := candidate["new_candidate"].(bool); isNew {
				nextCursor = id(link)
			}
			bounded, cancel := context.WithTimeout(geoBudget, 6*time.Second)
			e = menuRobots(bounded, f, link)
			if e == nil {
				body, _, _, e = f.cached(bounded, link)
			}
			cancel()
			if e != nil {
				failed++
				continue
			}
			r, e := parseRegionalOutlet(body, link, city, time.Now())
			if e != nil {
				failed++
				continue
			}
			if r == nil {
				continue
			}
			// Retain previously imported identity after an inconsequential source-name edit.
			if prior := byURL[link]; prior != nil {
				if chainName(str(prior, "address")) != chainName(str(r, "address")) {
					continue
				}
				r["key"] = prior["key"]
				r["name"] = prior["name"]
				for _, field := range []string{"duplicate_of", "alias_outlet_keys", "identity_review", "excluded_reason", "exclusion_evidence", "public_access", "public_access_evidence"} {
					if value, present := prior[field]; present {
						r[field] = value
					}
				}
			}
			writes[str(r, "key")] = r
		}
		if e = writeCatalogueRows(ctx, s, "outlets", writes); e != nil {
			return e
		}
		status := "OK"
		if failed > 0 || active < target {
			status = "PARTIAL"
		}
		row := Row{"source": name, "status": status, "checked": now(), "success": now(), "discovery_cursor": nextCursor, "detail": fmt.Sprintf("%d current saved outlets; target %d. %d source pages checked, %d saved, %d unavailable. Geographic scope: %s. Independent JAKIM mirror; cuisine suggestions are not menus.", active, target, checked, len(writes), failed, str(source, "scope"))}
		if e = s.Put(ctx, "health", name, row, false); e != nil {
			return e
		}
	}
	if publisherCount > 0 {
		if e = s.Put(ctx, "health", "Regional publisher rotation", Row{"source": "Regional publisher rotation", "status": "OK", "checked": now(), "success": now(), "next_source_index": (selected + 1) % publisherCount, "detail": "One publisher source refreshed per run, rotating across configured cities/providers; three-minute discovery budget leaves time for ratings, menus and publication."}, false); e != nil {
			return e
		}
	}
	if e = refreshRatings(ctx, s, root); e != nil {
		return e
	}
	return refreshMenus(ctx, s, root, 24)
}

func regionalIdentity(s string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !(unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_') }), " ")
}

var publisherBranchPath = regexp.MustCompile(`^/MY/[^/]+/[0-9]{10,}/[^/]+$`)
var publisherCategoryPath = regexp.MustCompile(`^/MY/[^/]+/[0-9]+/genre/193694197335994/Halal(?:\+|%2[Bb])Restaurant(?:/[0-9]+)?$`)
var publisherClosure = regexp.MustCompile(`(?i)permanently closed|telah ditutup|tutup kekal|non[- ]halal|serves alcohol|alcohol (?:is )?served|home[- ]based|delivery[- ]only|cloud kitchen|catering[- ]only|by appointment only`)
var publisherPostDate = regexp.MustCompile(`\b[0-9]{2}/[0-9]{2}/20[0-9]{2}\b`)
var publisherStreet = regexp.MustCompile(`(?i)\b(?:jalan|jln|lorong|lrg|lebuh|persiaran|taman|kampung|kompleks|mall|lot|pusat|medan|dataran|lebuhraya|gurney|road|street|gerai|halaman|pengkalan|lengkok|hilir|pasar)\b|\bPT\s+\d{3,}\b`)

func publisherRegionalLinks(body []byte, page string) ([]Row, []string, error) {
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return nil, nil, err
	}
	origin, err := safeURL(page)
	if err != nil {
		return nil, nil, err
	}
	branches, pages := []Row{}, []string{}
	seen := map[string]bool{}
	for _, a := range cascadia.QueryAll(doc, cascadia.MustCompile(`a[href]`)) {
		for _, attribute := range a.Attr {
			if attribute.Key != "href" {
				continue
			}
			ref, e := url.Parse(attribute.Val)
			if e != nil {
				continue
			}
			u := origin.ResolveReference(ref)
			if u.Host != origin.Host || seen[u.String()] {
				continue
			}
			seen[u.String()] = true
			if publisherBranchPath.MatchString(u.Path) {
				branches = append(branches, Row{"url": u.String(), "name": nodeText(a)})
			}
			if publisherCategoryPath.MatchString(u.Path) {
				pages = append(pages, u.String())
			}
		}
	}
	sort.Slice(branches, func(i, j int) bool { return id(str(branches[i], "url")) < id(str(branches[j], "url")) })
	return branches, pages, nil
}

// A publisher's explicitly assigned halal category is an attributed claim, not a certificate.
func parsePublisherRegionalOutlet(body []byte, link, city string, at time.Time, reviewedClaim ...string) (Row, error) {
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	text := nodeText(doc)
	explicitCategory := false
	for _, heading := range cascadia.QueryAll(doc, cascadia.MustCompile(`h3,h4`)) {
		if nodeText(heading) == "Category" && heading.Parent != nil && len(cascadia.QueryAll(heading.Parent, cascadia.MustCompile(`a[href*="/genre/193694197335994/"]`))) > 0 {
			explicitCategory = true
		}
	}
	// Generic category links are only hints. A manually reviewed, scoped claim
	// must still appear in this venue's own profile bio on each collection.
	claimText := ""
	if len(reviewedClaim) > 0 && len(strings.TrimSpace(reviewedClaim[0])) >= 10 {
		for _, meta := range cascadia.QueryAll(doc, cascadia.MustCompile(`meta[property="og:description"]`)) {
			bio := nodeAttr(meta, "content")
			if strings.Contains(strings.ToLower(strings.Join(strings.Fields(bio), " ")), strings.ToLower(strings.Join(strings.Fields(reviewedClaim[0]), " "))) {
				claimText = reviewedClaim[0]
			}
		}
	}
	if (!explicitCategory && claimText == "") || publisherClosure.MatchString(text) {
		return nil, nil
	}
	nodes, err := jsonLD(body)
	if err != nil {
		return nil, err
	}
	for _, node := range nodes {
		switch str(node, "@type") {
		case "Restaurant", "CafeOrCoffeeShop", "FastFoodRestaurant", "Bakery", "IceCreamShop":
		default:
			continue
		}
		name, address := str(node, "name"), object(node["address"])
		street := str(address, "streetAddress")
		parts := []string{}
		for _, field := range []string{"streetAddress", "addressLocality", "postalCode", "addressRegion"} {
			if v := str(address, field); v != "" {
				parts = append(parts, v)
			}
		}
		full := strings.Join(parts, ", ")
		geo := object(node["geo"])
		lat, ok1 := numeric(geo["latitude"])
		lon, ok2 := numeric(geo["longitude"])
		if name == "" || internalPremise.MatchString(name) || len(street) < 8 || !publisherStreet.MatchString(street) || !ok1 || !ok2 || !regionalGeo(city, full, lat, lon) {
			continue
		}
		if len(asRows(node["openingHoursSpecification"])) == 0 && str(node, "telephone") == "" {
			continue
		}
		latest := ""
		for _, value := range publisherPostDate.FindAllString(text, -1) {
			if parsed, e := time.Parse("02/01/2006", value); e == nil && parsed.Format("2006-01-02") > latest {
				latest = parsed.Format("2006-01-02")
			}
		}
		if latest != "" && latest < at.AddDate(-2, 0, 0).Format("2006-01-02") {
			continue
		}
		r := Row{"key": "my|" + city + "|foodyas|" + id(link), "name": name, "city": city, "address": full, "latitude": lat, "longitude": lon, "source": link, "source_kind": "Publisher halal category (Foodyas)", "claim": "Listed in Foodyas Halal Restaurant category; publisher classification, not verified halal certification. Confirm suitability with the restaurant.", "halal_basis": "Publisher halal category; certification unverified", "publisher_latest_post": latest, "operator_reference": node["url"], "first_seen": at.Format(time.RFC3339), "last_seen": at.Format(time.RFC3339)}
		if !explicitCategory {
			if latest == "" { // A scoped bio without recent operating evidence is held.
				continue
			}
			r["source_kind"] = "Scoped venue halal declaration published by Foodyas"
			r["claim"] = "This venue's own published profile declares: " + claimText + ". Attributed declaration only; not independently verified halal certification. Confirm current suitability with the restaurant."
			r["halal_basis"] = "Reviewed scoped profile declaration; certification unverified"
			r["reviewed_profile_claim"] = claimText
		}
		return r, nil
	}
	return nil, nil
}

func regionalSameBranch(a, b Row) bool {
	if str(a, "city") != str(b, "city") {
		return false
	}
	an, bn := chainName(str(a, "name")), chainName(str(b, "name"))
	if an == "" || bn == "" {
		return false
	}
	nameMatches := an == bn || len(an) >= 6 && strings.HasPrefix(bn, an+" ") || len(bn) >= 6 && strings.HasPrefix(an, bn+" ")
	if !nameMatches {
		return false
	}
	if chainName(str(a, "address")) == chainName(str(b, "address")) {
		return true
	}
	la, oka := numeric(a["latitude"])
	lb, okb := numeric(b["latitude"])
	loa, okc := numeric(a["longitude"])
	lob, okd := numeric(b["longitude"])
	return oka && okb && okc && okd && math.Abs(la-lb) < 0.0005 && math.Abs(loa-lob) < 0.0005 && ratingAddressMatch(str(a, "address"), b)
}

func refreshPublisherRegional(ctx context.Context, s Store, f *Fetcher, source Row, existing []Row) error {
	city := str(source, "city")
	name := "Regional discovery · Foodyas · " + city
	bounded, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	prior, err := s.Get(ctx, "health", name)
	if err != nil && !errors.Is(err, errMissing) {
		return err
	}
	cursor := str(prior, "discovery_cursor")
	areas := asStrings(source["category_urls"])
	if len(areas) == 0 {
		areas = []string{str(source, "url")}
	}
	start := 0
	if value, ok := numeric(prior["index_cursor"]); ok && value >= 0 {
		start = int(value) % len(areas)
	}
	pending := []string{}
	for i := 0; i < min(8, len(areas)); i++ {
		pending = append(pending, areas[(start+i)%len(areas)])
	}
	nextIndex := (start + min(8, len(areas))) % len(areas)
	seen, byURL := map[string]bool{}, map[string]Row{}
	for _, r := range existing {
		byURL[str(r, "source")] = r
	}
	candidates := map[string]Row{}
	for link := range object(source["profile_claims"]) {
		if u, e := safeURL(link); e == nil && u.Hostname() == "www.foodyas.com" && strings.HasPrefix(u.Path, "/MY/") {
			candidates[link] = Row{"url": link}
		}
	}
	failed := 0
	lastFetch := time.Time{}
	get := func(page string) ([]byte, error) {
		if wait := time.Until(lastFetch.Add(3 * time.Second)); wait > 0 {
			timer := time.NewTimer(wait)
			defer timer.Stop()
			select {
			case <-bounded.Done():
				return nil, bounded.Err()
			case <-timer.C:
			}
		}
		lastFetch = time.Now()
		if e := menuRobots(bounded, f, page); e != nil {
			return nil, e
		}
		body, _, _, e := f.cached(bounded, page)
		return body, e
	}
	for len(pending) > 0 && len(seen) < 20 && bounded.Err() == nil {
		page := pending[0]
		pending = pending[1:]
		if seen[page] {
			continue
		}
		seen[page] = true
		body, e := get(page)
		if e != nil {
			failed++
			if strings.Contains(e.Error(), "429") {
				break
			}
			continue
		}
		links, pages, e := publisherRegionalLinks(body, page)
		if e != nil {
			failed++
			continue
		}
		for _, r := range links {
			candidates[str(r, "url")] = r
		}
		for _, p := range pages {
			if !seen[p] {
				pending = append(pending, p)
			}
		}
	}
	queue := []string{}
	for link := range candidates {
		if byURL[link] == nil && str(object(source["skip_urls"]), link) == "" {
			queue = append(queue, link)
		}
	}
	sort.Slice(queue, func(i, j int) bool { return id(queue[i]) < id(queue[j]) })
	if len(queue) > 0 && id(queue[len(queue)-1]) <= cursor {
		cursor = ""
	}
	writes := map[string]Row{}
	checked, duplicates := 0, 0
	for _, link := range queue {
		if checked >= 10 || bounded.Err() != nil {
			break
		}
		if id(link) <= cursor {
			continue
		}
		checked++
		cursor = id(link)
		body, e := get(link)
		if e != nil {
			failed++
			if strings.Contains(e.Error(), "429") {
				break
			}
			continue
		}
		r, e := parsePublisherRegionalOutlet(body, link, city, time.Now(), str(object(source["profile_claims"]), link))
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
	return s.Put(ctx, "health", name, Row{"source": name, "status": status, "checked": now(), "success": now(), "discovery_cursor": cursor, "index_cursor": nextIndex, "detail": fmt.Sprintf("%d public category pages, %d candidates; %d detailed branches checked, %d saved, %d duplicate matches and %d unavailable. Explicit publisher halal category, branch address and coordinates required; certification is unverified. Existing observations retained.", len(seen), len(candidates), checked, len(writes), duplicates, failed)}, false)
}
