package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

type queryOnlyStore struct {
	*memoryStore
	query BrowseQuery
	calls int
}

func (s *queryOnlyStore) List(context.Context, string) ([]Row, error) {
	panic("web requests must never scan collections")
}
func (s *queryOnlyStore) QueryBrowse(_ context.Context, q BrowseQuery) (BrowsePage, error) {
	s.query = q
	s.calls++
	return BrowsePage{Items: []Row{{"name": "Cafe A"}}, NextCursor: "next", Sort: q.Sort}, nil
}

func TestBrowseRequestsUseOnlyMetadataAndLimitedQueries(t *testing.T) {
	s := &queryOnlyStore{memoryStore: newMemory()}
	s.Put(context.Background(), "public_meta", "dashboard", Row{"remote": true, "health": []Row{}, "generated": now()}, false)
	h := handler(s, ".")
	root := httptest.NewRecorder()
	h.ServeHTTP(root, httptest.NewRequest("GET", "/", nil))
	if root.Code != 200 || !strings.Contains(root.Body.String(), `"remote":true`) || s.calls != 0 {
		t.Fatal(root.Code, s.calls)
	}
	r := httptest.NewRecorder()
	h.ServeHTTP(r, httptest.NewRequest("GET", "/api/catalogue?city=Penang&menus=1&limit=12", nil))
	if r.Code != 200 || s.calls != 1 || s.query.City != "Penang" || !s.query.OnlyMenus || s.query.Limit != 12 {
		t.Fatal(r.Code, s.query)
	}
	for _, raw := range []string{"limit=0", "limit=1000", "city=Somewhere", "sort=random", "cursor=broken"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/api/catalogue?"+raw, nil))
		if w.Code != 400 {
			t.Fatal(raw, w.Code)
		}
	}
}

func TestBrowseIndexSupportsSubstringSearchAndPreservesScope(t *testing.T) {
	r := Row{"outlet_key": "a", "name": "Cafe A", "city": "Penang", "category": "Directory find", "first_seen": "2026-12-01T00:00:00Z", "menu_items": []Row{{"name": "Truffle Mushroom Ramen"}, {"name": "炒饭"}}, "menus": []Row{{"names": []string{"Cafe A", "Other branch"}, "outlet_keys": []string{"a", "b"}}}}
	key, fields, e := browseDocument(r, "restaurant", "generation")
	if e != nil || key != "restaurant|a" || fields["scope"] != "Penang" || fields["has_menu"] != true || fields["directory"] != true {
		t.Fatal(key, fields, e)
	}
	grams := fields["search_grams"].([]string)
	for _, q := range []string{"truffle", "ushroom", "mushroom ramen", "炒饭", "r"} {
		prefix := []rune(q)
		if !containsString(grams, string(prefix[:min(3, len(prefix))])) || !strings.Contains(fields["search_text"].(string), q) {
			t.Fatal("search omitted", q)
		}
	}
	var card Row
	json.Unmarshal([]byte(fields["json"].(string)), &card)
	if len(asRows(card["menu_items"])) != 2 || len(asStrings(asRows(card["menus"])[0]["names"])) != 1 {
		t.Fatal(card)
	}
	if len(asStrings(asRows(r["menus"])[0]["names"])) != 2 {
		t.Fatal("original snapshot mutated")
	}
}

func TestBrowseCursorCannotBeReusedWithDifferentFilters(t *testing.T) {
	q, e := parseBrowseQuery(url.Values{"city": {"Penang"}, "q": {"Ramen"}, "sort": {"opening"}})
	if e != nil || q.Sort != "name" {
		t.Fatal(q, e)
	}
	b, _ := json.Marshal(browseCursor{Value: "cafe", ID: "abc", Query: q.fingerprint()})
	q.Cursor = base64.RawURLEncoding.EncodeToString(b)
	if _, e = q.decodeCursor(); e != nil {
		t.Fatal(e)
	}
	q.City = "Singapore"
	if _, e = q.decodeCursor(); e == nil {
		t.Fatal("cross-filter cursor accepted")
	}
}

func TestExportStreamsSavedChunksWithoutLoadingCatalogue(t *testing.T) {
	s := &queryOnlyStore{memoryStore: newMemory()}
	ctx := context.Background()
	payload := strings.Repeat(`{"restaurant":"Cafe A"}`, 10000)
	var compressed bytes.Buffer
	z := gzip.NewWriter(&compressed)
	z.Write([]byte(payload))
	z.Close()
	if e := saveCache(ctx, s, "public-digest", compressed.Bytes(), "etag", "", now()); e != nil {
		t.Fatal(e)
	}
	for _, accept := range []string{"", "gzip", "gzip;q=0", "gzip;q=NaN"} {
		r := httptest.NewRequest("GET", "/digest.json", nil)
		r.Header.Set("Accept-Encoding", accept)
		w := httptest.NewRecorder()
		if e := serveDigestExport(ctx, s, w, r); e != nil {
			t.Fatal(e)
		}
		var body []byte
		if accept == "gzip" {
			z, e := gzip.NewReader(w.Body)
			if e != nil {
				t.Fatal(e)
			}
			body, e = io.ReadAll(z)
			if e != nil {
				t.Fatal(e)
			}
			z.Close()
		} else {
			body = w.Body.Bytes()
			if w.Header().Get("Content-Encoding") != "" {
				t.Fatal(accept)
			}
		}
		if string(body) != payload || s.calls != 0 {
			t.Fatal("export changed or queried catalogue")
		}
	}
}
