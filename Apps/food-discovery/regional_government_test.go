package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
)

func TestReviewedGovernmentBrochureNeverApprovesNewOrChangedOutlets(t *testing.T) {
	ctx := context.Background()
	link := "https://mypenang.gov.my/uploads/downloads/reviewed.pdf"
	body := []byte("%PDF-1.7\npreviously visually reviewed public brochure")
	sum := sha256.Sum256(body)
	hash := hex.EncodeToString(sum[:])
	for _, changed := range []bool{false, true} {
		s := newMemory()
		stamp := now()
		saveCache(ctx, s, "https://mypenang.gov.my/robots.txt", []byte("User-agent: *\nAllow: /\n"), "", "", stamp)
		current := body
		if changed {
			current = []byte("%PDF-1.7\nnew unreviewed marker or branch identity")
		}
		saveCache(ctx, s, link, current, "", "", stamp)
		old := Row{"key": "reviewed", "name": "Reviewed Cafe", "address": "10 Jalan Example, Penang", "city": "Penang", "source": link, "source_pdf_sha256": hash, "excluded_reason": "Reviewed restricted school premises", "public_access": false, "alias_outlet_keys": []string{"prior-alias"}, "last_seen": "2025-01-01T00:00:00Z"}
		s.Put(ctx, "outlets", "reviewed", old, false)
		source := Row{"city": "Penang", "reviewed_brochures": []Row{{"url": link, "sha256": hash, "edition": "2026", "reviewed_keys": []string{"reviewed", "missing-key-must-not-be-created"}}}}
		if e := refreshReviewedRegionalBrochures(ctx, s, newFetcher(s, 24), source, []Row{old}); e != nil {
			t.Fatal(e)
		}
		rows, _ := s.List(ctx, "outlets")
		if len(rows) != 1 || str(rows[0], "excluded_reason") != str(old, "excluded_reason") || rows[0]["public_access"] != false || str(rows[0], "last_seen") != str(old, "last_seen") || len(asStrings(rows[0]["alias_outlet_keys"])) != 1 {
			t.Fatal("Observation checks changed identities, access, dates, aliases or scope", changed, rows)
		}
		health, _ := s.Get(ctx, "health", "Regional discovery · reviewed government brochures · Penang")
		if changed {
			if str(health, "status") != "PARTIAL" || !strings.HasPrefix(str(health, "review_cache_key"), "internal-government-brochure-review|") || rows[0]["government_source_fetched"] != nil {
				t.Fatal("Changed PDF must be private review only", health, rows)
			}
			if _, e := s.Get(ctx, "cache", str(health, "review_cache_key")); e != nil {
				t.Fatal("Missing durable private review artifact", e)
			}
		} else if str(health, "status") != "OK" || str(rows[0], "government_source_fetched") != stamp {
			t.Fatal("Unchanged reviewed PDF observation not recorded", health, rows)
		}
	}
}
