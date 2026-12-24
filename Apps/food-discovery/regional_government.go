package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Check one previously reviewed brochure per regional run. PDF changes require
// a fresh visual marker/identity review; neither text nor food categories can
// approve new outlets here. Source checks never assert a fresh restaurant visit.
func refreshReviewedRegionalBrochures(ctx context.Context, s Store, f *Fetcher, source Row, existing []Row) error {
	brochures := asRows(source["reviewed_brochures"])
	if len(brochures) == 0 {
		return nil
	}
	name := "Regional discovery · reviewed government brochures · " + str(source, "city")
	previous, err := s.Get(ctx, "health", name)
	if err != nil && !errors.Is(err, errMissing) {
		return err
	}
	index := 0
	if value, ok := numeric(previous["next_brochure_index"]); ok && value >= 0 {
		index = int(value) % len(brochures)
	}
	brochure := brochures[index]
	link, expected := str(brochure, "url"), str(brochure, "sha256")
	u, err := safeURL(link)
	decoded, decodeErr := hex.DecodeString(expected)
	if err != nil || u.Scheme != "https" || u.Hostname() != "mypenang.gov.my" || !strings.HasSuffix(u.Path, ".pdf") || decodeErr != nil || len(decoded) != sha256.Size || len(asStrings(brochure["reviewed_keys"])) > 200 {
		return health(ctx, s, name, "ERROR", "Invalid reviewed government brochure manifest. Reviewed outlets retained; normal regional collection continues.", str(previous, "success"))
	}
	bounded, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	status, detail, fetched, reviewKey := "OK", "", "", ""
	err = menuRobots(bounded, f, link)
	var body []byte
	if err == nil {
		body, fetched, _, err = f.cached(bounded, link)
	}
	if err == nil && !bytes.HasPrefix(body, []byte("%PDF-")) {
		err = fmt.Errorf("reviewed brochure response is not a PDF")
	}
	if err != nil {
		status, detail = "ERROR", err.Error()+". Reviewed outlets retained; normal regional collection continues."
	} else {
		sum := sha256.Sum256(body)
		observed := hex.EncodeToString(sum[:])
		if observed != expected {
			status = "PARTIAL"
			reviewKey = "internal-government-brochure-review|" + id(link) + "|" + observed
			artifact, marshalErr := json.Marshal(Row{"provider": "Penang Global Tourism", "url": link, "edition": brochure["edition"], "checked": now(), "source_fetched": fetched, "approved_sha256": expected, "observed_sha256": observed, "reviewed_keys": brochure["reviewed_keys"], "source_bytes": len(body), "reason": "PDF bytes changed. Source body remains in the private fetch cache. Visual halal-marker, public-access and branch-identity review required before any approval or identity update."})
			if marshalErr != nil {
				return marshalErr
			}
			if err = saveCache(ctx, s, reviewKey, artifact, "", "", now()); err != nil {
				return err
			}
			detail = "Changed brochure held in private review evidence; no new outlets, eligibility changes or branch updates approved."
		} else {
			approved := map[string]bool{}
			for _, key := range asStrings(brochure["reviewed_keys"]) {
				approved[key] = true
			}
			writes := map[string]Row{}
			known := 0
			for _, old := range existing {
				if !approved[str(old, "key")] || str(old, "city") != str(source, "city") || str(old, "source") != link || str(old, "source_pdf_sha256") != expected {
					continue
				}
				known++
				if str(old, "government_source_fetched") == fetched {
					continue
				}
				row := clone(old)
				row["government_source_fetched"] = fetched
				row["government_source_check"] = "Reviewed PDF bytes unchanged; no assertion of a fresh restaurant visit or current certification."
				writes[str(row, "key")] = row
			}
			if len(writes) > 0 {
				if err = writeCatalogueRows(ctx, s, "outlets", writes); err != nil {
					return err
				}
			}
			detail = fmt.Sprintf("Unchanged reviewed %s PDF checked for %d already stored identities. Original publisher claims, branch identities, exclusions, aliases and observation dates retained; missing/new identities never automatically imported.", str(brochure, "edition"), known)
		}
	}
	row := clone(previous)
	row["source"], row["status"], row["checked"], row["detail"] = name, status, now(), detail
	row["next_brochure_index"], row["source_url"], row["source_fetched"] = (index+1)%len(brochures), link, fetched
	if status == "OK" {
		row["success"] = now()
		delete(row, "review_cache_key")
	}
	if reviewKey != "" {
		row["review_cache_key"] = reviewKey
	}
	return s.Put(ctx, "health", name, row, false)
}
