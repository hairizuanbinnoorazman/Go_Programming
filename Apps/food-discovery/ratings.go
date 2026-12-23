package main

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

func numeric(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case float32:
		return float64(x), true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case string:
		n, e := strconv.ParseFloat(x, 64)
		return n, e == nil
	}
	return 0, false
}
func validateRating(r Row) error {
	if str(r, "platform") == "" || str(r, "city") == "" || !knownCity(str(r, "city")) {
		return fmt.Errorf("rating needs platform and market")
	}
	if _, e := safeURL(str(r, "url")); e != nil {
		return e
	}
	if _, e := parseTime(str(r, "checked")); e != nil {
		return e
	}
	rating, ok := numeric(r["rating"])
	best, bok := numeric(r["best_rating"])
	if !ok || !bok || math.IsNaN(rating) || math.IsInf(rating, 0) || math.IsNaN(best) || math.IsInf(best, 0) || best <= 0 || best > 100 || rating < 0 || rating > best {
		return fmt.Errorf("invalid rating scale")
	}
	if value, present := r["review_count"]; present {
		count, ok := numeric(value)
		if !ok || math.IsNaN(count) || math.IsInf(count, 0) || count < 0 || math.Trunc(count) != count {
			return fmt.Errorf("invalid review count")
		}
	}
	if label := str(r, "review_count_label"); strings.ContainsAny(label, "<>\n\r") {
		return fmt.Errorf("invalid review count label")
	}
	return nil
}
func attachRatings(outlets, ratings []Row) {
	byKey := map[string][]Row{}
	for _, r := range ratings {
		if validateRating(r) != nil {
			continue
		}
		for _, key := range asStrings(r["outlet_keys"]) {
			byKey[key] = append(byKey[key], r)
		}
	}
	for _, r := range outlets {
		rows := []Row{}
		seen := map[string]bool{}
		for _, rating := range byKey[str(r, "outlet_key")] {
			if str(rating, "city") != str(r, "city") {
				continue
			}
			key := str(rating, "platform") + "|" + str(rating, "url")
			if seen[key] {
				continue
			}
			seen[key] = true
			rows = append(rows, clone(rating))
		}
		r["ratings"] = rows
	}
}

// Include every stored outlet, including fast food, without counting a chain
// profile or a second source as another restaurant. Curated cards remain included.
func allLocationCoverage(outlets, curated, menus, ratings []Row) Row {
	rows := []Row{}
	seen := map[string]bool{}
	identity := func(r Row) string {
		return str(r, "city") + "|" + restaurantName(str(r, "name")) + "|" + restaurantName(str(r, "address"))
	}
	for _, o := range outlets {
		if !knownCity(str(o, "city")) {
			continue
		}
		if str(o, "city") != "Singapore" {
			if expiry := str(o, "certificate_expires"); expiry != "" && expiry < regionalDay(time.Now()) {
				continue
			}
		}
		r := clone(o)
		r["outlet_key"] = o["key"]
		rows = append(rows, r)
		seen[identity(r)] = true
	}
	for _, r := range curated {
		if str(r, "outlet_key") != "" || seen[identity(r)] {
			continue
		}
		rows = append(rows, clone(r))
		seen[identity(r)] = true
	}
	attachMenus(rows, menus)
	attachRatings(rows, ratings)
	result := coverageReport(rows)
	byCity := result["by_city"].(map[string]Row)
	for _, city := range []string{"Singapore", "Johor Bahru", "Kuala Lumpur", "Penang"} {
		if byCity[city] == nil {
			byCity[city] = Row{"total": 0, "with_menus": 0}
		}
		c := byCity[city]
		total := c["total"].(int)
		count := c["with_menus"].(int)
		pct := 0.0
		if total > 0 {
			pct = 100 * float64(count) / float64(total)
		}
		c["percent"] = pct
		c["target_percent"] = 80
		c["additional_outlets_needed"] = max(0, (total*80+99)/100-count)
		target := 0
		if city != "Singapore" {
			target = 300
		}
		c["restaurant_target"] = target
		c["restaurant_target_met"] = total >= target
		c["menu_target_met"] = total > 0 && count*100 >= 80*total
		c["with_ratings"] = 0
	}
	rated := 0
	for _, r := range rows {
		if len(asRows(r["ratings"])) > 0 {
			rated++
			c := byCity[str(r, "city")]
			c["with_ratings"] = c["with_ratings"].(int) + 1
		}
	}
	result["with_ratings"] = rated
	result["scope"] = "All distinct outlets, including fast food, plus curated restaurants"
	return result
}
