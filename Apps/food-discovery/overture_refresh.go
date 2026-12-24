package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

const overtureHealthSource = "Overture monthly discovery"

func outletReviewMetadata(row Row) Row {
	result := Row{}
	for _, field := range []string{"duplicate_of", "alias_outlet_keys", "identity_review", "excluded_reason", "exclusion_evidence", "public_access", "public_access_evidence"} {
		if value, present := row[field]; present && value != nil {
			result[field] = value
		}
	}
	return result
}

func ingestionTimeout() (time.Duration, error) {
	seconds := 14 * 60
	if value := os.Getenv("FOOD_INGEST_TIMEOUT_SECONDS"); value != "" {
		n, err := strconv.Atoi(value)
		if err != nil || n < 180 || n > seconds {
			return 0, fmt.Errorf("FOOD_INGEST_TIMEOUT_SECONDS must be between 180 and 840")
		}
		seconds = n
	}
	return time.Duration(seconds) * time.Second, nil
}

func regionalCollectionContext(ctx context.Context) (context.Context, context.CancelFunc) {
	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(14 * time.Minute)
	}
	return context.WithDeadline(ctx, deadline.Add(-90*time.Second))
}

// This private collection input is never part of the public catalogue export.
func exportCollectionInput(ctx context.Context, s Store, out string) error {
	data := Row{}
	for _, table := range []string{"outlets", "health"} {
		rows, err := s.List(ctx, table)
		if err != nil {
			return err
		}
		data[table] = rows
	}
	if err := os.MkdirAll(out, 0700); err != nil {
		return err
	}
	body, err := json.Marshal(data)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(out, "collection-input.json"), body, 0600)
}

func recordOvertureFailure(ctx context.Context, s Store, detail string) error {
	previous, _ := s.Get(ctx, "health", overtureHealthSource)
	row := clone(previous)
	row["source"], row["status"], row["checked"], row["detail"] = overtureHealthSource, "ERROR", now(), detail+". Existing reviewed observations retained; normal regional collection continues."
	return s.Put(ctx, "health", overtureHealthSource, row, false)
}

func importKnownOvertureRefresh(ctx context.Context, s Store, file, reviewFile string) error {
	var snapshot struct {
		CatalogueSnapshot
		Report Row `json:"overture_refresh"`
	}
	body, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	if len(body) > 8_000_000 {
		return fmt.Errorf("Overture known-only snapshot exceeds bounded size")
	}
	if err = json.Unmarshal(body, &snapshot); err != nil {
		return err
	}
	if str(snapshot.Report, "provider") != "Overture" || snapshot.Report["known_only"] != true || str(snapshot.Report, "release") == "" || len(snapshot.Menus) != 0 || len(snapshot.Ratings) != 0 {
		return fmt.Errorf("monthly snapshot must contain only known reviewed Overture observations")
	}
	if _, err = parseTime(str(snapshot.Report, "checked")); err != nil {
		return err
	}
	existing, err := s.List(ctx, "outlets")
	if err != nil {
		return err
	}
	byKey := map[string]Row{}
	for _, row := range existing {
		byKey[str(row, "key")] = row
	}
	writes := map[string]Row{}
	held := []Row{}
	for _, observation := range snapshot.Outlets {
		key := str(observation, "key")
		previous := byKey[key]
		if previous == nil || str(previous, "overture_id") == "" || str(previous, "overture_id") != str(observation, "overture_id") || str(previous, "city") != str(observation, "city") || restaurantName(str(previous, "name")) != restaurantName(str(observation, "name")) || regionalIdentity(str(previous, "address")) != regionalIdentity(str(observation, "address")) {
			held = append(held, Row{"key": key, "reason": "New or changed identity requires review", "observation": observation})
			continue
		}
		if _, err = parseTime(str(observation, "last_seen")); err != nil {
			return err
		}
		// Start from the latest leased record. Staged exclusions, aliases,
		// access exceptions and identity reviews can never overwrite newer ones.
		row := clone(previous)
		for _, field := range []string{"last_seen", "overture_release", "source_observations", "source_licenses", "existence_confidence", "operating_status", "operator_websites", "phones", "observation_note"} {
			if value, present := observation[field]; present {
				row[field] = value
			}
		}
		if status := str(observation, "operating_status"); (status == "closed" || status == "permanently_closed") && str(previous, "excluded_reason") == "" {
			latestReview := outletReviewMetadata(previous)
			baseline, supplied := observation["overture_review_baseline"]
			currentJSON, _ := json.Marshal(latestReview)
			baselineJSON, _ := json.Marshal(outletReviewMetadata(object(baseline)))
			if (supplied && !bytes.Equal(currentJSON, baselineJSON)) || (!supplied && len(latestReview) > 0) {
				held = append(held, Row{"key": key, "reason": "Manual eligibility changed after staging; closure requires review", "observation": observation})
				continue
			}
			row["excluded_reason"] = "Current Overture source explicitly reports this reviewed branch closed"
			row["exclusion_evidence"] = Row{"url": previous["source"], "release": snapshot.Report["release"], "operating_status": status}
		}
		writes[key] = row
	}
	reviewBody, err := os.ReadFile(reviewFile)
	if err != nil {
		return err
	}
	if len(reviewBody) > 12_000_000 {
		return fmt.Errorf("Overture review artifact exceeds bounded size")
	}
	var review any
	if err = json.Unmarshal(reviewBody, &review); err != nil {
		return err
	}
	month := time.Now().UTC().Format("2006-01")
	artifact := Row{"refresh": snapshot.Report, "review_only": review, "held_after_lease": held, "checked": now()}
	for _, name := range []string{"overture-transfer-audit.json", "overture-vetting-audit.json"} {
		if audit, readErr := os.ReadFile(filepath.Join(filepath.Dir(reviewFile), name)); readErr == nil && len(audit) <= 4_000_000 {
			var value any
			if json.Unmarshal(audit, &value) == nil {
				artifact[name] = value
			}
		}
	}
	artifactBody, err := json.Marshal(artifact)
	if err != nil {
		return err
	}
	cacheKey := "internal-overture-review|" + month
	if err = saveCache(ctx, s, cacheKey, artifactBody, "", "", now()); err != nil {
		return err
	}
	if len(writes) > 0 {
		if err = writeCatalogueRows(ctx, s, "outlets", writes); err != nil {
			return err
		}
	}
	status := "OK"
	if missing, _ := numeric(snapshot.Report["known_not_refreshed"]); missing > 0 || len(held) > 0 {
		status = "PARTIAL"
	}
	row := Row{"source": overtureHealthSource, "status": status, "checked": now(), "success": now(), "last_success_month": month, "release": snapshot.Report["release"], "review_cache_key": cacheKey, "report": snapshot.Report, "detail": fmt.Sprintf("%d previously reviewed unchanged identities refreshed; %d identities held after the leased recheck. New/changed candidates are private review evidence only and never automatically added to the active catalogue.", len(writes), len(held))}
	return s.Put(ctx, "health", overtureHealthSource, row, false)
}

func exportOvertureReview(ctx context.Context, s Store, month, out string) error {
	if _, err := time.Parse("2006-01", month); err != nil {
		return err
	}
	row, err := s.Get(ctx, "cache", "internal-overture-review|"+month)
	if err != nil {
		return err
	}
	body, err := cacheBody(ctx, s, row)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(out, 0700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(out, "overture-review-only.json"), body, 0600)
}
