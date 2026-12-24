package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/andybalholm/cascadia"
	"golang.org/x/net/html"
)

var corporateSuffix = regexp.MustCompile(`(?i)\b(?:singapore\s+)?pte\.?\s*ltd\.?|\bsdn\.?\s*bhd\.?`)

func ratingName(s string) string { return chainName(corporateSuffix.ReplaceAllString(s, " ")) }
func ratingNameMatch(name string, r Row) bool {
	n := ratingName(name)
	target := ratingName(str(r, "name"))
	if n == target || strings.ReplaceAll(n, " ", "") == strings.ReplaceAll(target, " ", "") {
		return true
	}
	if len(n) < 6 {
		return false
	}
	return strings.HasPrefix(target, n+" ") || strings.HasPrefix(n, target+" ")
}
func ratingAddressMatch(address string, r Row) bool {
	a, b := chainName(address), chainName(str(r, "address"))
	if a == "" || b == "" {
		return false
	}
	if str(r, "city") == "Singapore" {
		postal := regexp.MustCompile(`\b\d{6}\b`).FindAllString(a, -1)
		for _, p := range postal {
			if strings.Contains(b, p) {
				return true
			}
		}
	}
	postalRE := regexp.MustCompile(`\b\d{5,6}\b`)
	pa, pb := postalRE.FindAllString(a, -1), postalRE.FindAllString(b, -1)
	if len(pa) > 0 && len(pb) > 0 {
		same := false
		for _, x := range pa {
			for _, y := range pb {
				if x == y {
					same = true
				}
			}
		}
		if !same {
			return false
		}
	}
	generic := map[string]bool{"jalan": true, "jln": true, "road": true, "street": true, "singapore": true, "malaysia": true, "johor": true, "bahru": true, "bharu": true, "kuala": true, "lumpur": true, "penang": true, "pulau": true, "pinang": true, "ground": true, "floor": true, "level": true, "lot": true, "taman": true, "sdn": true, "bhd": true, "the": true}
	numbers := regexp.MustCompile(`\b\d+[a-z]?\b`)
	sameNumber := false
	for _, n := range numbers.FindAllString(a, -1) {
		if strings.Contains(" "+b+" ", " "+n+" ") {
			sameNumber = true
		}
	}
	shared := 0
	seen := map[string]bool{}
	for _, word := range strings.Fields(a) {
		if generic[word] || seen[word] || len(word) < 3 {
			continue
		}
		if _, e := strconv.Atoi(word); e == nil {
			continue
		}
		if strings.Contains(" "+b+" ", " "+word+" ") {
			shared++
			seen[word] = true
		}
	}
	return sameNumber && shared >= 2
}
func ratingRow(source, platform, link string, value float64, count int, outlet Row) Row {
	return Row{"id": "rating-" + id(link+"|"+platform+"|"+str(outlet, "key")), "outlet_keys": []string{str(outlet, "key")}, "city": outlet["city"], "platform": platform, "reported_by": source, "rating": value, "best_rating": 5, "review_count": count, "url": link, "checked": now()}
}
func nodeAttr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}
func parseGoMakanRatings(body []byte, link string, outlets []Row) ([]Row, error) {
	doc, e := html.Parse(bytes.NewReader(body))
	if e != nil {
		return nil, e
	}
	result := []Row{}
	valueRE := regexp.MustCompile(`([0-5](?:\.\d+)?)\s+Google rating\s*\(([\d,]+)\)`)
	for _, card := range cascadia.QueryAll(doc, cascadia.MustCompile(".gd-card")) {
		state := nodeAttr(card, "data-s")
		city := ""
		switch state {
		case "kuala-lumpur":
			city = "Kuala Lumpur"
		case "penang":
			city = "Penang"
		case "johor":
			city = "Johor Bahru"
		}
		if city == "" {
			continue
		}
		name := selectText(card, "h3")
		address := ""
		for _, li := range cascadia.QueryAll(card, cascadia.MustCompile(".gd-info li")) {
			text := nodeText(li)
			if strings.Contains(text, "📍") {
				address = strings.TrimSpace(strings.TrimPrefix(text, "📍"))
			}
		}
		values := valueRE.FindStringSubmatch(nodeText(card))
		if len(values) == 0 {
			continue
		}
		value, _ := strconv.ParseFloat(values[1], 64)
		count, _ := strconv.Atoi(strings.ReplaceAll(values[2], ",", ""))
		matches := []Row{}
		for _, r := range outlets {
			if str(r, "city") == city && ratingNameMatch(name, r) && ratingAddressMatch(address, r) {
				matches = append(matches, r)
			}
		}
		if len(matches) != 1 {
			continue
		}
		result = append(result, ratingRow("Go Makan", "Google", link, value, count, matches[0]))
	}
	return result, nil
}
func parseMoreBetterRatings(body []byte, link string, outlets []Row) ([]Row, error) {
	doc, e := html.Parse(bytes.NewReader(body))
	if e != nil {
		return nil, e
	}
	rows := []Row{}
	valuesRE := regexp.MustCompile(`Google rating\s+([0-5](?:\.\d+)?)\s*\(([\d,]+) reviews(?:,\s*([^\)]+))?\)`)
	numberRE := regexp.MustCompile(`^\d+\.\s*`)
	for _, heading := range cascadia.QueryAll(doc, cascadia.MustCompile("h2")) {
		title := numberRE.ReplaceAllString(nodeText(heading), "")
		if !strings.Contains(title, "—") {
			continue
		}
		name := strings.TrimSpace(strings.SplitN(title, "—", 2)[0])
		var content strings.Builder
		for n := heading.NextSibling; n != nil; n = n.NextSibling {
			if n.Type == html.ElementNode && n.Data == "h2" {
				break
			}
			content.WriteString(nodeText(n))
			content.WriteByte(' ')
		}
		text := content.String()
		values := valuesRE.FindStringSubmatch(text)
		if len(values) == 0 {
			continue
		}
		value, _ := strconv.ParseFloat(values[1], 64)
		count, _ := strconv.Atoi(strings.ReplaceAll(values[2], ",", ""))
		branch := values[3]
		matches := []Row{}
		for _, r := range outlets {
			if str(r, "city") != "Singapore" || !ratingNameMatch(name, r) {
				continue
			}
			found := false
			if branch == "" {
				found = ratingAddressMatch(text, r)
			}
			if branch != "" {
				label := chainName(branch)
				address := chainName(str(r, "address"))
				if strings.Contains(strings.ReplaceAll(address, " ", ""), strings.ReplaceAll(label, " ", "")) {
					found = true
				} else {
					for _, w := range strings.Fields(label) {
						if len(w) >= 5 && w != "north" && w != "bridge" && w != "road" && w != "clementi" && strings.Contains(" "+address+" ", " "+w+" ") {
							found = true
						}
					}
				}
			}
			if found {
				matches = append(matches, r)
			}
		}
		if len(matches) != 1 {
			continue
		}
		rows = append(rows, ratingRow("MoreBetter", "Google", link, value, count, matches[0]))
	}
	return rows, nil
}

// Publisher observations enrich existing branches only; they never establish
// a restaurant's halal status or create new restaurants.
func publisherRatingMatches(name, address, city string, lat, lng float64, outlets []Row) []Row {
	matches := []Row{}
	for _, r := range outlets {
		if str(r, "city") != city || str(r, "duplicate_of") != "" || str(r, "excluded_reason") != "" || !ratingNameMatch(name, r) {
			continue
		}
		near := false
		if a, ok := numeric(r["latitude"]); ok && lat != 0 {
			if b, ok := numeric(r["longitude"]); ok && lng != 0 {
				near = math.Abs(a-lat) < 0.0007 && math.Abs(b-lng) < 0.0007
			}
		}
		if near || ratingAddressMatch(address, r) {
			matches = append(matches, r)
		}
	}
	return matches
}

func parseFoodTripRatings(body []byte, link, city string, outlets []Row) ([]Row, error) {
	doc, e := html.Parse(bytes.NewReader(body))
	if e != nil {
		return nil, e
	}
	rows := []Row{}
	values := regexp.MustCompile(`★\s*([0-5](?:\.\d+)?)\s*·\s*([\d,]+) Google reviews\s*·\s*(.+)$`)
	for _, card := range cascadia.QueryAll(doc, cascadia.MustCompile(`li[id^="p-"]`)) {
		name := selectText(card, "strong")
		hit := values.FindStringSubmatch(nodeText(card))
		if len(hit) == 0 || name == "" {
			continue
		}
		// Recognition labels precede the street address on some cards.
		address := hit[3]
		if i := strings.LastIndex(address, "·"); i >= 0 {
			address = strings.TrimSpace(address[i+len("·"):])
		}
		matches := publisherRatingMatches(name, address, city, 0, 0, outlets)
		if len(matches) != 1 {
			continue
		}
		value, _ := strconv.ParseFloat(hit[1], 64)
		count, _ := strconv.Atoi(strings.ReplaceAll(hit[2], ",", ""))
		rows = append(rows, ratingRow("FoodTrip", "Google", link+"#"+nodeAttr(card, "id"), value, count, matches[0]))
	}
	return rows, nil
}

func parseHHWTRatings(body []byte, link, city string, outlets []Row) ([]Row, error) {
	var published struct {
		Venues []Row `json:"venues"`
	}
	if bytes.HasPrefix(bytes.TrimSpace(body), []byte("{")) {
		if e := json.Unmarshal(body, &published); e != nil {
			return nil, e
		}
		return hhwtVenueRatings(published.Venues, link, city, outlets), nil
	}
	doc, e := html.Parse(bytes.NewReader(body))
	if e != nil {
		return nil, e
	}
	node := cascadia.Query(doc, cascadia.MustCompile("script#__NEXT_DATA__"))
	if node == nil {
		return nil, fmt.Errorf("HHWT page has no published venue data")
	}
	var data struct {
		Props struct {
			PageProps struct {
				VenueCatPage struct {
					Venues []Row `json:"venues"`
				} `json:"venueCatPage"`
			} `json:"pageProps"`
		} `json:"props"`
	}
	var payload strings.Builder
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == html.TextNode {
			payload.WriteString(child.Data)
		}
	}
	if e = json.Unmarshal([]byte(payload.String()), &data); e != nil {
		return nil, e
	}
	return hhwtVenueRatings(data.Props.PageProps.VenueCatPage.Venues, link, city, outlets), nil
}

func hhwtVenueRatings(venues []Row, link, city string, outlets []Row) []Row {
	rows := []Row{}
	for _, venue := range venues {
		if venue["is_business_closed"] == true || venue["is_test_venue"] == true {
			continue
		}
		value, vok := numeric(venue["rating_google"])
		count, cok := numeric(venue["rating_google_total"])
		if !vok || !cok || value <= 0 || value > 5 || count <= 0 || math.Trunc(count) != count {
			continue
		}
		lat, _ := numeric(venue["latitude"])
		lng, _ := numeric(venue["longitude"])
		matches := publisherRatingMatches(str(venue, "name"), str(venue, "address"), city, lat, lng, outlets)
		if len(matches) != 1 {
			continue
		}
		rows = append(rows, ratingRow("Have Halal Will Travel", "Google", link+"#venue-"+fmt.Sprint(venue["id"]), value, int(count), matches[0]))
	}
	return rows
}

func collectHHWTRatings(ctx context.Context, f *Fetcher, body []byte, link, city string, outlets []Row) ([]Row, error) {
	rows, e := parseHHWTRatings(body, link, city, outlets)
	if e != nil || !bytes.HasPrefix(bytes.TrimSpace(body), []byte("{")) {
		return rows, e
	}
	var data struct {
		PageCount int `json:"page_count"`
	}
	if e = json.Unmarshal(body, &data); e != nil {
		return nil, e
	}
	if data.PageCount > 75 {
		return nil, fmt.Errorf("HHWT pagination exceeds bounded collection limit")
	}
	u, e := url.Parse(link)
	if e != nil {
		return nil, e
	}
	for page := 2; page <= data.PageCount; page++ {
		// Keep the publisher URL's parameter order stable across native and
		// offline collection so the same observation retains its identity.
		u.RawQuery = regexp.MustCompile(`(^|&)page=\d+`).ReplaceAllString(u.RawQuery, "${1}page="+strconv.Itoa(page))
		pageURL := u.String()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Second):
		}
		bounded, cancel := context.WithTimeout(ctx, 12*time.Second)
		e = menuRobots(bounded, f, pageURL)
		var next []byte
		if e == nil {
			next, _, _, e = f.cached(bounded, pageURL)
		}
		cancel()
		if e != nil {
			return nil, e
		}
		more, err := parseHHWTRatings(next, pageURL, city, outlets)
		if err != nil {
			return nil, err
		}
		rows = append(rows, more...)
	}
	return rows, nil
}
func refreshRatings(ctx context.Context, s Store, root string) error {
	sources, e := readRows(filepath.Join(root, "rating-sources.json"))
	if e != nil {
		return e
	}
	outlets, e := s.List(ctx, "outlets")
	if e != nil {
		return e
	}
	healthRows, e := s.List(ctx, "health")
	if e != nil {
		return e
	}
	attempted := map[string]string{}
	for _, row := range healthRows {
		attempted[str(row, "source")] = str(row, "checked")
	}
	sort.SliceStable(sources, func(i, j int) bool {
		return attempted["Ratings · "+str(sources[i], "name")] < attempted["Ratings · "+str(sources[j], "name")]
	})
	budget, stop := context.WithTimeout(ctx, 5*time.Minute)
	defer stop()
	f := newFetcher(s, 24)
	for index, source := range sources {
		if e = ctx.Err(); e != nil {
			return e
		}
		if budget.Err() != nil {
			return health(ctx, s, "Ratings refresh backlog", "PARTIAL", fmt.Sprintf("%d of %d rating sources attempted within the run budget; older attempts are prioritised next run. Existing observations retained.", index, len(sources)), now())
		}
		link := str(source, "url")
		name := "Ratings · " + str(source, "name")
		bounded, cancel := context.WithTimeout(budget, 12*time.Second)
		e = menuRobots(bounded, f, link)
		var body []byte
		if e == nil {
			body, _, _, e = f.cached(bounded, link)
		}
		cancel()
		if e != nil {
			if e = health(ctx, s, name, "ERROR", e.Error()+". Existing ratings retained.", ""); e != nil {
				return e
			}
			continue
		}
		rows := []Row{}
		switch str(source, "parser") {
		case "go-makan":
			rows, e = parseGoMakanRatings(body, link, outlets)
		case "morebetter":
			rows, e = parseMoreBetterRatings(body, link, outlets)
		case "foodtrip":
			rows, e = parseFoodTripRatings(body, link, str(source, "city"), outlets)
		case "hhwt":
			rows, e = collectHHWTRatings(budget, f, body, link, str(source, "city"), outlets)
		default:
			return fmt.Errorf("unknown rating source parser")
		}
		if e != nil {
			if e = health(ctx, s, name, "ERROR", e.Error()+". Existing ratings retained.", ""); e != nil {
				return e
			}
			continue
		}
		writes := map[string]Row{}
		for _, r := range rows {
			if e = validateRating(r); e != nil {
				return e
			}
			writes[str(r, "id")] = r
		}
		if e = writeCatalogueRows(ctx, s, "ratings", writes); e != nil {
			return e
		}
		status := "OK"
		if len(writes) == 0 {
			status = "PARTIAL"
		}
		if e = health(ctx, s, name, status, fmt.Sprintf("%d outlet-specific rating/review-count observations. Google values are quoted by this publisher, not verified through the Google API. Ambiguous branches skipped.", len(writes)), now()); e != nil {
			return e
		}
	}
	return health(ctx, s, "Ratings refresh backlog", "OK", fmt.Sprintf("All %d configured rating sources attempted within the run budget. Failed sources retain existing observations.", len(sources)), now())
}
