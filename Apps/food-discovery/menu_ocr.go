package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/oauth2/google"
)

// An opt-in, bounded OCR pass over publicly listed photos. It uses the runtime
// identity; no API key or account identifier belongs in the source tree.
func refreshPhotoMenus(ctx context.Context, s Store, places, outlets []Row, known map[string]Row) error {
	limit, _ := strconv.Atoi(os.Getenv("OCR_IMAGE_LIMIT"))
	if limit <= 0 {
		return nil
	}
	if limit > 1000 {
		limit = 1000
	}
	byCert := map[string][]Row{}
	covered := map[string]bool{}
	for _, o := range outlets {
		byCert[str(o, "number")] = append(byCert[str(o, "number")], o)
	}
	for _, m := range known {
		for _, key := range asStrings(m["outlet_keys"]) {
			covered[key] = true
		}
	}
	type candidate struct {
		photo string
		place Row
	}
	candidates := []candidate{}
	seen := map[string]bool{}
	for _, p := range places {
		matched := byCert[str(p, "halalCert")]
		if len(matched) == 0 {
			continue
		}
		hasMenu := false
		for _, o := range matched {
			if covered[str(o, "key")] {
				hasMenu = true
			}
		}
		if hasMenu {
			continue
		}
		for _, photo := range asStrings(p["photos"]) {
			if _, e := safeURL(photo); e != nil || seen[photo] {
				continue
			}
			seen[photo] = true
			candidates = append(candidates, candidate{photo, p})
			if len(candidates) >= limit {
				break
			}
		}
		if len(candidates) >= limit {
			break
		}
	}
	if len(candidates) == 0 {
		return health(ctx, s, "Menu photo OCR", "PARTIAL", "No unmatched, publicly listed photos available for this pass.", now())
	}
	client, e := google.DefaultClient(ctx, "https://www.googleapis.com/auth/cloud-platform")
	if e != nil {
		return e
	}
	client.Timeout = 45 * time.Second
	imported := map[string]Row{}
	checked := 0
	apiCalls := 0
	for _, c := range candidates {
		if e = ctx.Err(); e != nil {
			return e
		}
		cacheKey := "vision-menu-photo:" + c.photo
		cached, e := s.Get(ctx, "cache", cacheKey)
		if e != nil && !errors.Is(e, errMissing) {
			return e
		}
		text := ""
		if cached != nil {
			text = str(cached, "ocr_text")
		} else {
			payload, _ := json.Marshal(map[string]any{"requests": []any{map[string]any{"image": map[string]any{"source": map[string]string{"imageUri": c.photo}}, "features": []any{map[string]string{"type": "DOCUMENT_TEXT_DETECTION"}}}}})
			req, e := http.NewRequestWithContext(ctx, http.MethodPost, "https://vision.googleapis.com/v1/images:annotate", bytes.NewReader(payload))
			if e != nil {
				return e
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Goog-User-Project", os.Getenv("GOOGLE_CLOUD_PROJECT"))
			response, e := client.Do(req)
			if e != nil {
				return health(ctx, s, "Menu photo OCR", "ERROR", fmt.Sprintf("OCR request failed: %v. Existing menus retained.", e), "")
			}
			body, readErr := io.ReadAll(io.LimitReader(response.Body, 6_000_001))
			response.Body.Close()
			apiCalls++
			if readErr != nil {
				return readErr
			}
			if response.StatusCode != http.StatusOK {
				return health(ctx, s, "Menu photo OCR", "ERROR", fmt.Sprintf("Vision returned HTTP %d; check API enablement and runtime service usage permissions. Existing menus retained.", response.StatusCode), "")
			}
			var result struct {
				Responses []struct {
					FullTextAnnotation struct {
						Text string `json:"text"`
					} `json:"fullTextAnnotation"`
					Error *struct {
						Message string `json:"message"`
					} `json:"error"`
				} `json:"responses"`
			}
			if e = json.Unmarshal(body, &result); e != nil {
				return e
			}
			if len(result.Responses) != 1 {
				return errors.New("unexpected Vision response")
			}
			if result.Responses[0].Error != nil {
				continue
			}
			text = result.Responses[0].FullTextAnnotation.Text
			if e = s.Put(ctx, "cache", cacheKey, Row{"url": c.photo, "ocr_text": text, "fetched": now()}, false); e != nil {
				return e
			}
		}
		checked++
		// Only same-line dish/currency/price pairs are accepted. Do not guess pairings
		// across columns, infer dishes from food photographs, or fill missing prices.
		lines := []string{}
		for _, line := range strings.Split(text, "\n") {
			price := menuPrice.FindStringIndex(line)
			if price == nil || price[0] < 3 {
				continue
			}
			name := strings.Trim(strings.TrimSpace(line[:price[0]]), ".-: ")
			lower := strings.ToLower(name)
			if len(name) > 100 || strings.Contains(lower, "gst") || strings.Contains(lower, "total") || strings.Contains(lower, "delivery") || strings.Contains(lower, "minimum") {
				continue
			}
			lines = append(lines, "- "+name+" — "+line[price[0]:price[1]])
		}
		if len(lines) < 2 {
			continue
		}
		p := clone(c.place)
		p["id"] = "photo-" + id(c.photo)
		p["menu"] = strings.Join(lines, "\n")
		rows, e := publicMenuRows([]Row{p}, outlets, now())
		if e != nil {
			return e
		}
		for key, m := range rows {
			m["source_kind"] = "OCR of public menu photo"
			m["photo_url"] = c.photo
			m["partial"] = true
			m["price_note"] = "Machine transcription; check the linked original photo for prices, errors and availability."
			imported[key] = m
		}
	}
	if e = writeCatalogueRows(ctx, s, "menus", imported); e != nil {
		return e
	}
	return health(ctx, s, "Menu photo OCR", "PARTIAL", fmt.Sprintf("%d photos checked; %d billable API requests; %d photo menus with at least two explicit dish/price pairs. Others need review; target not assumed complete.", checked, apiCalls, len(imported)), now())
}
