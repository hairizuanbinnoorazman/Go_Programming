package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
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

var internalPremise = regexp.MustCompile(`(?i)\b(?:central kitchen|butchery|hospital|dietetics|food services department|processing|manufacturing|production|warehouse|katering|catering|kilang|dapur berpusat|staff cafeteria|main kitchen|cold kitchen|hot kitchen|pastry|beverage counter|banquet|butcher|in room dining|room service|western kitchen|chinese kitchen|malay kitchen|commissary|dapur utama|dapur hotel|pastri|butler pantry|all day dining kitchen)\b`)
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
		return pgAddress.MatchString(address) && !regexp.MustCompile(`(?i)\b(?:kedah|perak|selangor)\b`).MatchString(address) && lat >= 4.99 && lat <= 5.61 && lon >= 100.13 && lon <= 100.63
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
		if name == "" || fastFood.MatchString(name) || internalPremise.MatchString(name) || !ok1 || !ok2 || !regionalGeo(city, address, lat, lon) {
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
		if fastFood.MatchString(name) || internalPremise.MatchString(name) {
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
	geoBudget, stopGeo := context.WithTimeout(ctx, 5*time.Minute)
	defer stopGeo()
	for _, source := range sources {
		city := str(source, "city")
		if city == "Singapore" || !knownCity(city) {
			return fmt.Errorf("invalid regional discovery city")
		}
		page := str(source, "url")
		name := "Regional discovery · " + city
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
			if expiry := str(r, "certificate_expires"); expiry == "" || expiry >= regionalDay(time.Now()) {
				active++
			}
		}
		sort.Slice(known, func(i, j int) bool { return str(known[i], "last_seen") < str(known[j], "last_seen") })
		queue := []Row{}
		target := 300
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
	if e = refreshRatings(ctx, s, root); e != nil {
		return e
	}
	return refreshMenus(ctx, s, root, 24)
}

func regionalIdentity(s string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !(unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_') }), " ")
}
