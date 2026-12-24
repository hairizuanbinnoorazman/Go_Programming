package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestMonthlyRefreshPreservesLatestReviewsAndHoldsNewIdentities(t *testing.T) {
	ctx := context.Background()
	s := newMemory()
	current := Row{"key": "known", "overture_id": "gers-known", "name": "Public Cafe", "address": "1 Jalan Example", "city": "Penang", "source": "https://example.com/known", "first_seen": "2020-01-01T00:00:00Z", "last_seen": now(), "excluded_reason": "Newer review: restricted premises", "public_access": false, "alias_outlet_keys": []string{"reviewed-alias"}}
	s.Put(ctx, "outlets", "known", current, false)
	staged := clone(current)
	staged["excluded_reason"], staged["public_access"], staged["alias_outlet_keys"] = "", true, []string{"stale-alias"}
	staged["overture_release"] = "2026-12-16.0"
	unknown := clone(staged)
	unknown["key"], unknown["overture_id"] = "new", "gers-new"
	dir := t.TempDir()
	file, review := filepath.Join(dir, "snapshot.json"), filepath.Join(dir, "review.json")
	body, _ := json.Marshal(Row{"outlets": []Row{staged, unknown}, "overture_refresh": Row{"provider": "Overture", "known_only": true, "release": "2026-12-16.0", "checked": now()}})
	os.WriteFile(file, body, 0600)
	os.WriteFile(review, []byte(`{"new_candidates":[{"name":"Unreviewed candidate"}]}`), 0600)
	if err := importKnownOvertureRefresh(ctx, s, file, review); err != nil {
		t.Fatal(err)
	}
	rows, _ := s.List(ctx, "outlets")
	got, _ := s.Get(ctx, "outlets", "known")
	if len(rows) != 1 || got["excluded_reason"] != current["excluded_reason"] || got["public_access"] != false || asStrings(got["alias_outlet_keys"])[0] != "reviewed-alias" || got["first_seen"] != current["first_seen"] {
		t.Fatal(rows)
	}
	health, _ := s.Get(ctx, "health", overtureHealthSource)
	if health["last_success_month"] != time.Now().UTC().Format("2006-01") || health["status"] != "PARTIAL" {
		t.Fatal(health)
	}
	if err := exportOvertureReview(ctx, s, time.Now().UTC().Format("2006-01"), dir); err != nil {
		t.Fatal(err)
	}
	if body, err := os.ReadFile(filepath.Join(dir, "overture-review-only.json")); err != nil || len(body) == 0 {
		t.Fatal(err)
	}
	if err := recordOvertureFailure(ctx, s, "source unavailable"); err != nil {
		t.Fatal(err)
	}
	health, _ = s.Get(ctx, "health", overtureHealthSource)
	if health["last_success_month"] != time.Now().UTC().Format("2006-01") {
		t.Fatal("failure erased persistent monthly gate", health)
	}
}

func TestIngestionAndCollectionBudgetsReservePublicationBeforeLeaseExpiry(t *testing.T) {
	t.Setenv("FOOD_INGEST_TIMEOUT_SECONDS", "720")
	if timeout, err := ingestionTimeout(); err != nil || timeout != 12*time.Minute {
		t.Fatal(timeout, err)
	}
	t.Setenv("FOOD_INGEST_TIMEOUT_SECONDS", "900")
	if _, err := ingestionTimeout(); err == nil {
		t.Fatal("deadline can reach lease expiry")
	}
	deadline := time.Now().Add(12 * time.Minute)
	ctx, stop := context.WithDeadline(context.Background(), deadline)
	defer stop()
	collection, cancel := regionalCollectionContext(ctx)
	defer cancel()
	got, _ := collection.Deadline()
	if deadline.Sub(got) != 90*time.Second {
		t.Fatal(got, deadline)
	}
}

func TestMonthlyClosureCannotOverrideNewerPublicAccessReview(t *testing.T) {
	for _, newerReview := range []bool{false, true} {
		s := newMemory()
		ctx := context.Background()
		current := Row{"key": "known", "overture_id": "gers", "name": "Cafe", "address": "1 Jalan Cafe", "city": "Penang", "source": "https://example.com/cafe", "last_seen": now()}
		if newerReview {
			current["public_access"], current["public_access_evidence"] = true, "https://example.com/current-access"
		}
		s.Put(ctx, "outlets", "known", current, false)
		staged := clone(current)
		staged["operating_status"] = "permanently_closed"
		staged["overture_review_baseline"] = Row{"public_access": nil, "public_access_evidence": nil, "excluded_reason": nil}
		dir := t.TempDir()
		file, review := filepath.Join(dir, "snapshot.json"), filepath.Join(dir, "review.json")
		body, _ := json.Marshal(Row{"outlets": []Row{staged}, "overture_refresh": Row{"provider": "Overture", "known_only": true, "release": "2026-12-16.0", "checked": now()}})
		os.WriteFile(file, body, 0600)
		os.WriteFile(review, []byte(`{}`), 0600)
		if err := importKnownOvertureRefresh(ctx, s, file, review); err != nil {
			t.Fatal(err)
		}
		got, _ := s.Get(ctx, "outlets", "known")
		if newerReview && str(got, "excluded_reason") != "" {
			t.Fatal("staged closure replaced a newer access review", got)
		}
		if !newerReview && str(got, "excluded_reason") == "" {
			t.Fatal("unchanged reviewed identity ignored explicit closure", got)
		}
	}
}
