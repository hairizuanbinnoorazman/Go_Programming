package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"cloud.google.com/go/firestore"
	"google.golang.org/api/iterator"
)

// These slices are read-only; avoid JSON round-trips for already decoded rows.
func rowSlice(v any) []Row {
	switch rows := v.(type) {
	case []Row:
		return rows
	case []any:
		result := make([]Row, 0, len(rows))
		for _, value := range rows {
			result = append(result, object(value))
		}
		return result
	}
	return nil
}
func browseMenuSummaries(v any) []Row {
	result := []Row{}
	for _, menu := range rowSlice(v) {
		row := clone(menu)
		delete(row, "outlet_keys")
		delete(row, "brands")
		names := asStrings(row["names"])
		if len(names) > 1 {
			row["names"] = names[:1]
		}
		result = append(result, row)
	}
	return result
}
func browseCard(row Row) Row {
	card := clone(row)
	if _, ok := card["menus"]; ok {
		card["menus"] = browseMenuSummaries(card["menus"])
	}
	if _, ok := card["outlets"]; ok {
		outlets := []Row{}
		for _, outlet := range rowSlice(card["outlets"]) {
			copy := clone(outlet)
			copy["menus"] = browseMenuSummaries(copy["menus"])
			outlets = append(outlets, copy)
		}
		card["outlets"] = outlets
	}
	return card
}
func browseSearchText(row Row) string {
	values := []string{str(row, "name"), str(row, "chain"), str(row, "item"), str(row, "address"), str(row, "venue"), str(row, "organizer"), str(row, "reason")}
	for _, item := range rowSlice(row["items"]) {
		values = append(values, str(item, "item"))
	}
	for _, item := range rowSlice(row["menu_items"]) {
		values = append(values, str(item, "name"))
	}
	return strings.ToLower(strings.Join(values, " "))
}
func searchGrams(text string) []string {
	runes := []rune(text)
	seen := map[string]bool{}
	for width := 1; width <= 3; width++ {
		for i := 0; i+width <= len(runes); i++ {
			seen[string(runes[i:i+width])] = true
		}
	}
	grams := make([]string, 0, len(seen))
	for gram := range seen {
		grams = append(grams, gram)
	}
	sort.Strings(grams)
	return grams
}
func browseKey(row Row, kind string) string {
	key := str(row, "outlet_key")
	if key == "" {
		key = str(row, "city") + "|" + str(row, "name") + "|" + str(row, "address")
	}
	if kind == "fastfood" || kind == "seasonal" {
		key = str(row, "chain_id") + "|" + str(row, "market")
	} else if kind == "events" {
		key = str(row, "url") + "|" + str(row, "name") + "|" + str(row, "start")
	}
	return kind + "|" + key
}

func browseDocument(row Row, kind, generation string) (string, map[string]any, error) {
	card := browseCard(row)
	scope := str(row, "city")
	name := str(row, "name")
	if kind == "fastfood" || kind == "seasonal" {
		scope = str(row, "market")
		if name == "" {
			name = str(row, "chain")
		}
	} else if kind == "events" {
		// Event pages retain their chronological order using the ascending key.
		name = str(row, "start") + "|" + name
	}
	first := str(row, "first_seen")
	if parsed, e := parseTime(first); e == nil {
		first = parsed.UTC().Format(time.RFC3339Nano)
	}
	opening := "0|" + first
	if date := str(row, "opening_date"); date != "" {
		opening = "1|" + date + "|" + first
	}
	body, e := json.Marshal(card)
	if e != nil {
		return "", nil, e
	}
	text := browseSearchText(card)
	doc := map[string]any{"json": string(body), "kind": kind, "scope": scope, "directory": str(row, "category") == "Directory find", "has_menu": len(rowSlice(row["menu_items"])) > 0, "name_sort": restaurantName(name), "opening_sort": opening, "discovery_sort": first, "search_text": text, "search_grams": searchGrams(text), "generation": generation}
	encoded, e := json.Marshal(doc)
	if e != nil || len(encoded) > 900_000 {
		return "", nil, fmt.Errorf("catalogue card exceeds document limit: %s", name)
	}
	return browseKey(row, kind), doc, nil
}

// Only ingestion jobs build the read model and full export. Web requests query it.
func (s *FireStore) PublishBrowse(ctx context.Context, data Row) error {
	generation := now()
	type pendingCard struct {
		row  Row
		kind string
	}
	// Deduplicate using lightweight references. Build and write encoded cards
	// in bounded batches rather than retaining every JSON/index document.
	cards := map[string]pendingCard{}
	for kind, field := range map[string]string{"restaurant": "restaurants", "fastfood": "fast_food", "seasonal": "seasonal", "events": "events"} {
		for _, row := range rowSlice(data[field]) {
			cards[browseKey(row, kind)] = pendingCard{row, kind}
		}
	}
	// Preserve validation-before-write behavior, including encoded document
	// size limits. Discard each checked document rather than retaining all of
	// them; immutable source rows are encoded again for the bounded writes.
	for _, card := range cards {
		if _, _, e := browseDocument(card.row, card.kind, generation); e != nil {
			return e
		}
	}
	writer := s.client.BulkWriter(ctx)
	defer writer.End()
	writes := []*firestore.BulkWriterJob{}
	flush := func() error {
		writer.Flush()
		for _, job := range writes {
			if _, e := job.Results(); e != nil {
				return e
			}
		}
		clear(writes)
		writes = writes[:0]
		return nil
	}
	for _, card := range cards {
		key, doc, e := browseDocument(card.row, card.kind, generation)
		if e != nil {
			return e
		}
		job, e := writer.Set(s.doc("browse_cards", key), doc)
		if e != nil {
			return e
		}
		writes = append(writes, job)
		if len(writes) >= 128 {
			if e = flush(); e != nil {
				return e
			}
		}
	}
	if e := flush(); e != nil {
		return e
	}
	var compressed bytes.Buffer
	zipper, _ := gzip.NewWriterLevel(&compressed, gzip.BestSpeed)
	if e := json.NewEncoder(zipper).Encode(data); e != nil {
		return e
	}
	if e := zipper.Close(); e != nil {
		return e
	}
	if e := saveCache(ctx, s, "public-digest", compressed.Bytes(), `"`+id(compressed.String())+`"`, "", generation); e != nil {
		return e
	}
	meta := Row{"remote": true, "generated": data["generated"], "all_location_coverage": data["all_location_coverage"], "coverage": data["coverage"], "health": data["health"], "restaurants": []Row{}, "fast_food": []Row{}, "seasonal": []Row{}, "events": data["events"], "menu_item_count": data["menu_item_count"], "pending_articles": data["pending_articles"]}
	profiles := []Row{}
	for _, chain := range rowSlice(data["fast_food"]) {
		profiles = append(profiles, Row{"chain_id": chain["chain_id"], "market": chain["market"], "status": chain["status"], "url": chain["url"]})
	}
	meta["chain_profiles"] = profiles
	if e := s.Put(ctx, "public_meta", "dashboard", meta, false); e != nil {
		return e
	}
	// The ingestion lease makes this cleanup exclusive; only obsolete read-model
	// documents are removed. Original outlets, menus and ratings remain untouched.
	old := s.client.Collection(s.prefix + "browse_cards").Select("generation").Documents(ctx)
	defer old.Stop()
	deletes := []*firestore.BulkWriterJob{}
	for {
		doc, e := old.Next()
		if e == iterator.Done {
			break
		}
		if e != nil {
			return e
		}
		if doc.Data()["generation"] != generation {
			job, err := writer.Delete(doc.Ref)
			if err != nil {
				return err
			}
			deletes = append(deletes, job)
		}
	}
	writer.Flush()
	for _, job := range deletes {
		if _, e := job.Results(); e != nil {
			return e
		}
	}
	return nil
}
