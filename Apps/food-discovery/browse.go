package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"cloud.google.com/go/firestore"
	"google.golang.org/api/iterator"
)

type BrowseQuery struct {
	View, City, Search, Sort, Cursor string
	OnlyMenus                        bool
	Limit                            int
}
type BrowsePage struct {
	Items      []Row  `json:"items"`
	NextCursor string `json:"next_cursor"`
	Sort       string `json:"sort"`
}
type browseReader interface {
	QueryBrowse(context.Context, BrowseQuery) (BrowsePage, error)
}
type browseCursor struct{ Value, ID, Query string }

func parseBrowseQuery(v url.Values) (BrowseQuery, error) {
	q := BrowseQuery{View: v.Get("view"), City: v.Get("city"), Search: strings.ToLower(strings.TrimSpace(v.Get("q"))), Sort: v.Get("sort"), Cursor: v.Get("cursor"), OnlyMenus: v.Get("menus") == "1", Limit: 24}
	if q.View == "" {
		q.View = "discover"
	}
	if q.Sort == "" {
		q.Sort = "opening"
	}
	if q.City == "All cities" {
		q.City = ""
	}
	if raw := v.Get("limit"); raw != "" {
		n, e := strconv.Atoi(raw)
		if e != nil || n < 1 || n > 60 {
			return q, fmt.Errorf("limit must be between 1 and 60")
		}
		q.Limit = n
	}
	if q.View != "discover" && q.View != "directory" && q.View != "fastfood" && q.View != "seasonal" && q.View != "events" || q.City != "" && !knownCity(q.City) || q.Sort != "name" && q.Sort != "opening" && q.Sort != "discovery" || len(q.Search) > 300 || len(q.Cursor) > 4096 {
		return q, fmt.Errorf("invalid catalogue filters")
	}
	if q.Search != "" || q.View == "fastfood" || q.View == "seasonal" || q.View == "events" {
		q.Sort = "name"
	}
	if q.Cursor != "" {
		_, e := q.decodeCursor()
		if e != nil {
			return q, e
		}
	}
	return q, nil
}
func (q BrowseQuery) kind() string {
	if q.View == "discover" || q.View == "directory" {
		return "restaurant"
	}
	return q.View
}
func (q BrowseQuery) scope() string {
	if q.City != "" && (q.View == "fastfood" || q.View == "seasonal") && q.City != "Singapore" {
		return "Malaysia"
	}
	return q.City
}
func (q BrowseQuery) fingerprint() string {
	return id(fmt.Sprintf("%s|%s|%s|%s|%t|%d", q.View, q.City, q.Search, q.Sort, q.OnlyMenus, q.Limit))
}
func (q BrowseQuery) decodeCursor() (browseCursor, error) {
	var c browseCursor
	b, e := base64.RawURLEncoding.DecodeString(q.Cursor)
	if e != nil || json.Unmarshal(b, &c) != nil || c.Query != q.fingerprint() || c.ID == "" || len(c.ID) > 200 || strings.Contains(c.ID, "/") {
		return c, fmt.Errorf("invalid page cursor; restart the search")
	}
	return c, nil
}
func (q BrowseQuery) order() (string, firestore.Direction) {
	if q.Sort == "opening" {
		return "opening_sort", firestore.Desc
	}
	if q.Sort == "discovery" {
		return "discovery_sort", firestore.Desc
	}
	return "name_sort", firestore.Asc
}

func (s *FireStore) QueryBrowse(ctx context.Context, q BrowseQuery) (BrowsePage, error) {
	page := BrowsePage{Items: []Row{}, Sort: q.Sort}
	collection := s.client.Collection(s.prefix + "browse_cards")
	query := collection.Where("kind", "==", q.kind())
	if scope := q.scope(); scope != "" {
		query = query.Where("scope", "==", scope)
	}
	if q.Search != "" {
		prefix := []rune(q.Search)
		query = query.Where("search_grams", "array-contains", string(prefix[:min(3, len(prefix))]))
	} else {
		if q.View == "directory" {
			query = query.Where("directory", "==", true)
		}
		if q.OnlyMenus && (q.kind() == "restaurant" || q.View == "fastfood") {
			query = query.Where("has_menu", "==", true)
		}
	}
	field, direction := q.order()
	query = query.OrderBy(field, direction).OrderBy(firestore.DocumentID, direction)
	if q.Cursor != "" {
		cursor, e := q.decodeCursor()
		if e != nil {
			return page, e
		}
		query = query.StartAfter(cursor.Value, collection.Doc(cursor.ID))
	}
	// Substring search uses a short indexed gram, then verifies the full phrase.
	// Reads remain bounded even for common search terms and post-filters.
	scanLimit := q.Limit * 8
	it := query.Select("json", "search_text", "directory", "has_menu", field).Limit(scanLimit + 1).Documents(ctx)
	defer it.Stop()
	var last *firestore.DocumentSnapshot
	for scanned := 0; scanned < scanLimit && len(page.Items) < q.Limit; scanned++ {
		doc, e := it.Next()
		if e == iterator.Done {
			return page, nil
		}
		if e != nil {
			return page, e
		}
		last = doc
		fields := doc.Data()
		if q.Search != "" && !strings.Contains(fields["search_text"].(string), q.Search) || q.View == "directory" && fields["directory"] != true || q.OnlyMenus && (q.kind() == "restaurant" || q.View == "fastfood") && fields["has_menu"] != true {
			continue
		}
		var row Row
		if e = json.Unmarshal([]byte(fields["json"].(string)), &row); e != nil {
			return page, e
		}
		if q.City != "" && (q.View == "fastfood" || q.View == "seasonal") && !containsString(asStrings(row["cities"]), q.City) {
			continue
		}
		if q.View == "events" && len(upcomingEvents([]Row{row}, time.Now())) == 0 {
			continue
		}
		page.Items = append(page.Items, row)
	}
	if _, e := it.Next(); e != nil && e != iterator.Done {
		return page, e
	} else if e == nil && last != nil {
		value, _ := last.DataAt(field)
		cursor, _ := json.Marshal(browseCursor{Value: value.(string), ID: last.Ref.ID, Query: q.fingerprint()})
		page.NextCursor = base64.RawURLEncoding.EncodeToString(cursor)
	}
	return page, nil
}

func containsString(values []string, value string) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}
