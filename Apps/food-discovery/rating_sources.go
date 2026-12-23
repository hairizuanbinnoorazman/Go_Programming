package main

import (
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"regexp"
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
func refreshRatings(ctx context.Context, s Store, root string) error {
	sources, e := readRows(filepath.Join(root, "rating-sources.json"))
	if e != nil {
		return e
	}
	outlets, e := s.List(ctx, "outlets")
	if e != nil {
		return e
	}
	f := newFetcher(s, 24)
	for _, source := range sources {
		link := str(source, "url")
		name := "Ratings · " + str(source, "name")
		bounded, cancel := context.WithTimeout(ctx, 12*time.Second)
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
		default:
			return fmt.Errorf("unknown rating source parser")
		}
		if e != nil {
			return e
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
	return nil
}
