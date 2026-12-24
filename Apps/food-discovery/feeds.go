package main

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"golang.org/x/net/html"
)

const directory = "https://halal.muis.gov.sg/halal/establishments"

var foodWords = regexp.MustCompile(`(?i)sandwich|\bsubs?\b|wings?|drumlets?|sundae|chocolate|birria|food|eat|restaurant|cafe|café|coffee|bakery|bake|dining|dinner|lunch|breakfast|halal|ramen|chicken|beef|kebab|pizza|burger|dessert|cake|buffet|stall|menu|steamboat|hotpot|meal|noodle|rice|donut|doughnut|roti|nasi|sushi|hawker|kopi|makanan|kedai makan|masakan|restoran|kafe`)
var openingWords = regexp.MustCompile(`(?i)\b(?:opens?|opened|opening|launch(?:es|ed)?|new restaurant|new cafe)\b`)

func safeURL(raw string) (*url.URL, error) {
	u, e := url.Parse(raw)
	if e != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, errors.New("expected an http(s) source URL")
	}
	return u, nil
}
func canonical(raw string) (string, error) {
	u, e := safeURL(raw)
	if e != nil {
		return "", e
	}
	q := u.Query()
	for k := range q {
		if strings.HasPrefix(k, "utm_") || k == "gclid" || k == "fbclid" {
			q.Del(k)
		}
	}
	u.Host = strings.ToLower(u.Host)
	u.RawQuery = q.Encode()
	u.Fragment = ""
	return u.String(), nil
}
func plain(s string) string {
	t := html.NewTokenizer(strings.NewReader(s))
	parts := []string{}
	for {
		switch t.Next() {
		case html.ErrorToken:
			return strings.Join(strings.Fields(strings.Join(parts, " ")), " ")
		case html.TextToken:
			parts = append(parts, string(t.Text()))
		}
	}
}
func parseTime(s string) (time.Time, error) {
	for _, layout := range []string{time.RFC3339Nano, time.RFC1123Z, time.RFC1123, time.RFC822Z, time.RFC822, "Mon, 2 Jan 2006 15:04:05 -0700", "2006-01-02T15:04:05", "2006-01-02"} {
		if t, e := time.Parse(layout, s); e == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("invalid date %q", s)
}

type Feed struct {
	Name string `json:"name"`
	City string `json:"city"`
	URL  string `json:"url"`
}
type Config struct {
	Feeds             []Feed   `json:"feeds"`
	Queries           []string `json:"muis_queries"`
	Hours             float64  `json:"cache_hours"`
	DirectorySnapshot string   `json:"directory_snapshot_url"`
	PublicMenuAPI     string   `json:"public_menu_api"`
}

func readConfig(path string) (Config, error) {
	c := Config{Hours: 24}
	b, e := os.ReadFile(path)
	if e == nil {
		e = json.Unmarshal(b, &c)
	}
	if c.Hours < 0 {
		return c, errors.New("cache_hours must be nonnegative")
	}
	return c, e
}

type feedLink struct {
	Href string `xml:"href,attr"`
	Rel  string `xml:"rel,attr"`
	Text string `xml:",chardata"`
}
type feedItem struct {
	Title     string     `xml:"title"`
	Links     []feedLink `xml:"link"`
	PubDate   string     `xml:"pubDate"`
	Published string     `xml:"published"`
	Updated   string     `xml:"updated"`
}

func parseFeed(body []byte, source Feed) ([]Row, error) {
	var root struct {
		Channel struct {
			Items []feedItem `xml:"item"`
		} `xml:"channel"`
		Entries []feedItem `xml:"entry"`
	}
	if e := xml.Unmarshal(body, &root); e != nil {
		return nil, e
	}
	items := root.Channel.Items
	if len(items) == 0 {
		items = root.Entries
	}
	result := []Row{}
	for _, item := range items {
		title := plain(item.Title)
		if !foodWords.MatchString(title) {
			continue
		}
		link := ""
		for _, l := range item.Links {
			if l.Rel == "" || l.Rel == "alternate" {
				link = strings.TrimSpace(l.Text)
				if link == "" {
					link = l.Href
				}
				if link != "" {
					break
				}
			}
		}
		link, e := canonical(link)
		if e != nil {
			continue
		}
		stamp := item.PubDate
		if stamp == "" {
			stamp = item.Published
		}
		if stamp == "" {
			stamp = item.Updated
		}
		if t, e := parseTime(stamp); e == nil {
			stamp = t.UTC().Format(time.RFC3339)
		} else {
			stamp = ""
		}
		signal := "Food article"
		if openingWords.MatchString(title) {
			signal = "Opening or launch mentioned"
		}
		result = append(result, Row{"url": link, "title": title, "city": source.City, "source": source.Name, "published": stamp, "signal": signal})
	}
	return result, nil
}

type Fetcher struct {
	store          Store
	client         *http.Client
	hours          float64
	directory, api string
}

func newFetcher(s Store, hours float64) *Fetcher {
	jar, _ := cookiejar.New(nil)
	return &Fetcher{s, &http.Client{Timeout: 25 * time.Second, Jar: jar, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("too many redirects")
		}
		_, e := safeURL(r.URL.String())
		return e
	}}, hours, directory, "https://halal.muis.gov.sg/api/halal/establishments"}
}
func (f *Fetcher) request(ctx context.Context, u string, data []byte, headers http.Header) ([]byte, http.Header, int, error) {
	if _, e := safeURL(u); e != nil {
		return nil, nil, 0, e
	}
	method := "GET"
	if data != nil {
		method = "POST"
	}
	req, e := http.NewRequestWithContext(ctx, method, u, bytes.NewReader(data))
	if e != nil {
		return nil, nil, 0, e
	}
	req.Header = headers.Clone()
	if req.Header == nil {
		req.Header = make(http.Header)
	}
	req.Header.Set("User-Agent", "PersonalFoodDiscovery/1.0 (public feeds; low frequency)")
	resp, e := f.client.Do(req)
	if e != nil {
		return nil, nil, 0, e
	}
	defer resp.Body.Close()
	if resp.StatusCode == 304 {
		return nil, resp.Header, 304, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, nil, resp.StatusCode, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	b, e := io.ReadAll(io.LimitReader(resp.Body, 6_000_001))
	if len(b) > 6_000_000 {
		return nil, nil, 0, errors.New("response exceeds 6 MB limit")
	}
	return b, resp.Header, resp.StatusCode, e
}
func fresh(r Row, hours float64) bool {
	t, e := parseTime(str(r, "fetched"))
	return e == nil && time.Since(t) < time.Duration(hours*float64(time.Hour))
}
func (f *Fetcher) cached(ctx context.Context, u string) ([]byte, string, string, error) {
	old, e := f.store.Get(ctx, "cache", u)
	if e != nil && !errors.Is(e, errMissing) {
		return nil, "", "", e
	}
	if e == nil && fresh(old, f.hours) {
		b, e := cacheBody(ctx, f.store, old)
		return b, str(old, "fetched"), "cached", e
	}
	h := make(http.Header)
	if old != nil {
		if v := str(old, "etag"); v != "" {
			h.Set("If-None-Match", v)
		}
		if v := str(old, "modified"); v != "" {
			h.Set("If-Modified-Since", v)
		}
	}
	b, rh, code, e := f.request(ctx, u, nil, h)
	if e != nil {
		return nil, "", "", e
	}
	if code == 304 {
		if old == nil {
			return nil, "", "", errors.New("304 without cache")
		}
		b, e = cacheBody(ctx, f.store, old)
		if e != nil {
			return nil, "", "", e
		}
		rh.Set("ETag", str(old, "etag"))
		rh.Set("Last-Modified", str(old, "modified"))
	}
	stamp := now()
	e = saveCache(ctx, f.store, u, b, rh.Get("ETag"), rh.Get("Last-Modified"), stamp)
	return b, stamp, "fetched", e
}
func health(ctx context.Context, s Store, name, status, detail, success string) error {
	return s.Put(ctx, "health", name, Row{"source": name, "checked": now(), "success": success, "status": status, "detail": detail}, false)
}
func refresh(ctx context.Context, s Store, c Config) error {
	f := newFetcher(s, c.Hours)
	for _, source := range c.Feeds {
		b, stamp, mode, e := f.cached(ctx, source.URL)
		var rows []Row
		if e == nil {
			rows, e = parseFeed(b, source)
		}
		if e == nil {
			for _, r := range rows {
				r["first_seen"] = stamp
				r["last_seen"] = stamp
				if e = s.Put(ctx, "leads", str(r, "url"), r, false); e != nil {
					return e
				}
			}
		}
		if e != nil {
			e = health(ctx, s, source.Name, "ERROR", e.Error(), "")
		} else {
			e = health(ctx, s, source.Name, "OK", fmt.Sprintf("%d food leads in feed; %s", len(rows), mode), stamp)
		}
		if e != nil {
			return e
		}
	}
	for _, query := range c.Queries {
		count, total, stamp, e := f.muis(ctx, query)
		if e != nil {
			e = health(ctx, s, "MUIS · "+query, "ERROR", e.Error(), "")
		} else {
			status := "OK"
			if total > count {
				status = "PARTIAL"
			}
			e = health(ctx, s, "MUIS · "+query, status, fmt.Sprintf("%d returned / %d reported. Search watchlist only.", count, total), stamp)
		}
		if e != nil {
			return e
		}
	}
	return nil
}
func csrfToken(b []byte) string {
	t := html.NewTokenizer(bytes.NewReader(b))
	for {
		tt := t.Next()
		if tt == html.ErrorToken {
			return ""
		}
		if tt == html.StartTagToken || tt == html.SelfClosingTagToken {
			tok := t.Token()
			if tok.Data != "input" {
				continue
			}
			name, value := "", ""
			for _, a := range tok.Attr {
				if a.Key == "name" {
					name = a.Val
				}
				if a.Key == "value" {
					value = a.Val
				}
			}
			if name == "__RequestVerificationToken" {
				return value
			}
		}
	}
}
func (f *Fetcher) muis(ctx context.Context, query string) (int, int, string, error) {
	key := f.directory + "?watch=" + url.QueryEscape(query)
	old, e := f.store.Get(ctx, "cache", key)
	if e != nil && !errors.Is(e, errMissing) {
		return 0, 0, "", e
	}
	var b []byte
	stamp := ""
	cached := old != nil && fresh(old, f.hours)
	if cached {
		b, e = cacheBody(ctx, f.store, old)
		stamp = str(old, "fetched")
	} else {
		var page []byte
		page, _, _, e = f.request(ctx, f.directory, nil, nil)
		if e == nil {
			token := csrfToken(page)
			if token == "" {
				return 0, 0, "", errors.New("MUIS form token not found")
			}
			payload, _ := json.Marshal(map[string]string{"text": query})
			b, _, _, e = f.request(ctx, f.api, payload, http.Header{"Content-Type": {"application/json"}, "X-Csrf-Token": {token}, "Referer": {f.directory}})
			stamp = now()
		}
	}
	if e != nil {
		return 0, 0, "", e
	}
	var result struct {
		Data  []Row `json:"data"`
		Total *int  `json:"totalRecords"`
	}
	if e = json.Unmarshal(b, &result); e != nil {
		return 0, 0, "", e
	}
	if result.Data == nil {
		return 0, 0, "", errors.New("unexpected MUIS schema")
	}
	outlets := []Row{}
	for _, r := range result.Data {
		number := fmt.Sprint(r["number"])
		if number == "" || number == "<nil>" || str(r, "address") == "" || str(r, "name") == "" {
			return 0, 0, "", errors.New("unexpected MUIS outlet schema")
		}
		k := number + "|" + strings.ToLower(strings.TrimSpace(str(r, "address")))
		outlets = append(outlets, Row{"key": k, "name": str(r, "name"), "address": str(r, "address"), "city": "Singapore", "number": number, "first_seen": stamp, "last_seen": stamp, "source": directory})
	}
	if !cached {
		if e = saveCache(ctx, f.store, key, b, "", "", stamp); e != nil {
			return 0, 0, "", e
		}
		select {
		case <-ctx.Done():
			return 0, 0, "", ctx.Err()
		case <-time.After(time.Second):
		}
	}
	for _, r := range outlets {
		if e = f.store.Put(ctx, "outlets", str(r, "key"), r, false); e != nil {
			return 0, 0, "", e
		}
	}
	total := len(outlets)
	if result.Total != nil {
		total = *result.Total
	}
	return len(outlets), total, stamp, nil
}
