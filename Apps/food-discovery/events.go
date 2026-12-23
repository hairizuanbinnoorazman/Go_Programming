package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/andybalholm/cascadia"
	"golang.org/x/net/html"
)

func optionalRows(path string) ([]Row, error) {
	rows, e := readRows(path)
	if os.IsNotExist(e) {
		return []Row{}, nil
	}
	return rows, e
}

func jsonLD(body []byte) ([]Row, error) {
	doc, e := html.Parse(bytes.NewReader(body))
	if e != nil {
		return nil, e
	}
	rows := []Row{}
	var walk func(any, int)
	walk = func(v any, depth int) {
		if depth > 32 || len(rows) > 2000 {
			return
		}
		switch x := v.(type) {
		case []any:
			for _, y := range x {
				walk(y, depth+1)
			}
		case map[string]any:
			if x["@type"] != nil {
				rows = append(rows, Row(x))
			}
			for _, y := range x {
				walk(y, depth+1)
			}
		}
	}
	for _, n := range cascadia.QueryAll(doc, cascadia.MustCompile(`script[type="application/ld+json"]`)) {
		var b strings.Builder
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if c.Type == html.TextNode {
				b.WriteString(c.Data)
			}
		}
		var v any
		if json.Unmarshal([]byte(b.String()), &v) == nil {
			walk(v, 0)
		}
	}
	return rows, nil
}

var eventWords = regexp.MustCompile(`(?i)food[ -]*(?:fest(?:ival)?|fair|expo|market|bazaar|carnival)|bazaar|pasar[ -]*malam|salam\s*fest|salaam\s*fest|twilight|mak[ -]*besar|flea|gastrobeats|night[ -]*market|matsuri`)

func parseEventPage(body []byte, source string) ([]Row, error) {
	nodes, e := jsonLD(body)
	if e != nil {
		return nil, e
	}
	rows := []Row{}
	for _, n := range nodes {
		kind := fmt.Sprint(n["@type"])
		if !strings.Contains(kind, "Event") && !strings.Contains(kind, "Festival") {
			continue
		}
		name := str(n, "name")
		if !eventWords.MatchString(name + " " + str(n, "description")) {
			continue
		}
		start, e := parseTime(str(n, "startDate"))
		if e != nil {
			continue
		}
		endRaw := str(n, "endDate")
		if endRaw == "" {
			endRaw = str(n, "startDate")
		}
		end, e := parseTime(endRaw)
		if e != nil || end.Before(start) {
			continue
		}
		loc, _ := n["location"].(map[string]any)
		if loc == nil {
			continue
		}
		place := Row(loc)
		address := ""
		if a, ok := place["address"].(map[string]any); ok {
			address = str(Row(a), "streetAddress")
			country := str(Row(a), "addressCountry")
			if country != "" && country != "SG" && country != "Singapore" {
				continue
			}
		} else {
			address = str(place, "address")
		}
		if str(place, "name") == "" {
			continue
		}
		link := str(n, "url")
		if link == "" {
			link = source
		}
		if _, e = safeURL(link); e != nil {
			continue
		}
		admission := "Check organiser"
		if offer, ok := n["offers"].(map[string]any); ok {
			if p, ok := offer["price"]; ok {
				admission = fmt.Sprint(p) + " " + str(Row(offer), "priceCurrency")
			}
		}
		if free, ok := n["isAccessibleForFree"].(bool); ok && free {
			admission = "Free entry"
		}
		organizer := ""
		if org, ok := n["organizer"].(map[string]any); ok {
			organizer = str(Row(org), "name")
		}
		rows = append(rows, Row{"id": id(link), "name": name, "city": "Singapore", "start": n["startDate"], "end": endRaw, "venue": place["name"], "address": address, "admission": admission, "organizer": organizer, "cancelled": strings.Contains(str(n, "eventStatus"), "Cancelled"), "url": link, "checked": now(), "references": []Row{{"url": link, "label": "Event listing", "date": now()}}})
	}
	return rows, nil
}

func refreshEvents(ctx context.Context, s Store, root string, hours float64) error {
	sources, e := optionalRows(filepath.Join(root, "event-sources.json"))
	if e != nil {
		return e
	}
	f := newFetcher(s, hours)
	seen := map[string]bool{}
	writes := map[string]Row{}
	failures := 0
	for _, source := range sources {
		origin, e := safeURL(str(source, "url"))
		if e != nil {
			return e
		}
		queue := []string{origin.String()}
		pages := 0
		for len(queue) > 0 && pages < 15 {
			page := queue[0]
			queue = queue[1:]
			if seen[page] {
				continue
			}
			seen[page] = true
			pages++
			bounded, cancel := context.WithTimeout(ctx, 6*time.Second)
			e = menuRobots(bounded, f, page)
			var body []byte
			if e == nil {
				body, _, _, e = f.cached(bounded, page)
			}
			cancel()
			if e != nil {
				failures++
				continue
			}
			rows, e := parseEventPage(body, page)
			if e != nil {
				failures++
				continue
			}
			for _, r := range rows {
				writes[str(r, "id")] = r
			}
			doc, e := html.Parse(bytes.NewReader(body))
			if e != nil {
				continue
			}
			for _, n := range cascadia.QueryAll(doc, cascadia.MustCompile("a[href]")) {
				text := nodeText(n)
				if !eventWords.MatchString(text) {
					continue
				}
				for _, a := range n.Attr {
					if a.Key == "href" {
						ref, e := url.Parse(a.Val)
						if e != nil {
							continue
						}
						u := origin.ResolveReference(ref)
						if u.Host == origin.Host && u.Scheme == origin.Scheme && strings.HasPrefix(u.Path, "/events/") && !seen[u.String()] {
							queue = append(queue, u.String())
						}
					}
				}
			}
		}
	}
	if e = writeCatalogueRows(ctx, s, "events", writes); e != nil {
		return e
	}
	status := "OK"
	if failures > 0 {
		status = "PARTIAL"
	}
	return health(ctx, s, "Food fairs and bazaars", status, fmt.Sprintf("%d dated food/bazaar event listings saved; %d unavailable pages. Check organiser updates and individual vendors.", len(writes), failures), now())
}

func upcomingEvents(rows []Row, at time.Time) []Row {
	result := []Row{}
	seen := map[string]Row{}
	sgt := time.FixedZone("SGT", 8*3600)
	for _, r := range rows {
		if !eventWords.MatchString(str(r, "name")) {
			continue
		}
		if cancelled, _ := r["cancelled"].(bool); cancelled {
			continue
		}
		start, e := parseTime(str(r, "start"))
		if e != nil {
			continue
		}
		end, e := parseTime(str(r, "end"))
		if e != nil || end.Before(start) {
			continue
		}
		if len(str(r, "end")) == 10 {
			end = time.Date(end.Year(), end.Month(), end.Day(), 23, 59, 59, 0, sgt)
		}
		if end.Before(at) || start.After(at.AddDate(0, 3, 0)) {
			continue
		}
		if _, e = safeURL(str(r, "url")); e != nil {
			continue
		}
		key := chainName(str(r, "name")) + "|" + start.In(sgt).Format("2006-01-02")
		if prior := seen[key]; prior != nil {
			prior["references"] = append(asRows(prior["references"]), asRows(r["references"])...)
			continue
		}
		c := clone(r)
		seen[key] = c
		result = append(result, c)
	}
	sort.Slice(result, func(i, j int) bool {
		a, _ := parseTime(str(result[i], "start"))
		b, _ := parseTime(str(result[j], "start"))
		if a.Equal(b) {
			return str(result[i], "name") < str(result[j], "name")
		}
		return a.Before(b)
	})
	return result
}

func eventCalendar(rows []Row) string {
	escape := func(s string) string {
		return strings.NewReplacer("\\", "\\\\", "\r", "", "\n", "\\n", ",", "\\,", ";", "\\;").Replace(s)
	}
	var b strings.Builder
	b.WriteString("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Food Discovery//Food Events//EN\r\n")
	for _, r := range rows {
		start, e := parseTime(str(r, "start"))
		if e != nil {
			continue
		}
		end, e := parseTime(str(r, "end"))
		if e != nil {
			continue
		}
		fmt.Fprintf(&b, "BEGIN:VEVENT\r\nUID:%s@food-discovery\r\nDTSTAMP:%s\r\n", id(str(r, "url")+str(r, "start")), time.Now().UTC().Format("20060102T150405Z"))
		if len(str(r, "start")) == 10 && len(str(r, "end")) == 10 {
			fmt.Fprintf(&b, "DTSTART;VALUE=DATE:%s\r\nDTEND;VALUE=DATE:%s\r\n", start.Format("20060102"), end.AddDate(0, 0, 1).Format("20060102"))
		} else {
			fmt.Fprintf(&b, "DTSTART:%s\r\nDTEND:%s\r\n", start.UTC().Format("20060102T150405Z"), end.UTC().Format("20060102T150405Z"))
		}
		fmt.Fprintf(&b, "SUMMARY:%s\r\nLOCATION:%s\r\nURL:%s\r\nEND:VEVENT\r\n", escape(str(r, "name")), escape(str(r, "venue")+", "+str(r, "address")), str(r, "url"))
	}
	b.WriteString("END:VCALENDAR\r\n")
	return b.String()
}
