package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestRegionalListingFeedFiltersAndPreservesCertificateIdentity(t *testing.T) {
	at := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	valid := Row{"name": "Cafe A, (OPERATOR SDN BHD)", "address": "1 Jalan Example, 10300 Penang", "comp_code": "COMP-TEST", "lat": 5.4, "lng": 100.3, "expiry": "31/12/2027", "menu_items": 5000, "menu_tags": []string{"rice"}}
	otherState := clone(valid)
	otherState["address"] = "1 Jalan Example, Kedah"
	expired := clone(valid)
	expired["expiry"] = "23/12/2026"
	kitchen := clone(valid)
	kitchen["name"] = "Hospital central kitchen"
	body, _ := json.Marshal([]Row{valid, otherState, expired, kitchen})
	rows, e := regionalListingRows(body, "https://example.com/listings", "Penang", at)
	key := "my|Penang|" + id("COMP-TEST|"+regionalIdentity(str(valid, "address")))
	if e != nil || len(rows) != 1 || str(rows[key], "name") != "Cafe A" {
		t.Fatal(rows, e)
	}
	if _, present := rows[key]["menu_items"]; present {
		t.Fatal("certificate portfolio count became a menu")
	}
	for _, input := range []string{"[]", "{}", `[{"name":"incomplete"}]`} {
		if _, e := regionalListingRows([]byte(input), "https://example.com", "Penang", at); e == nil {
			t.Fatal("invalid feed accepted", input)
		}
	}
}

func TestAllLocationCoverageRequiresOneThousandRestaurants(t *testing.T) {
	report := allLocationCoverage([]Row{{"key": "a", "name": "Cafe A", "city": "Johor Bahru", "address": "1 Road"}}, nil, nil, nil)
	city := report["by_city"].(map[string]Row)["Johor Bahru"]
	if city["restaurant_target"] != 1000 || city["restaurant_target_met"] != false || city["additional_restaurants_needed"] != 999 || city["menu_target_met"] != false {
		t.Fatal(city)
	}
	penang := report["by_city"].(map[string]Row)["Penang"]
	if penang["restaurant_target"] != 1000 || penang["target_percent"] != 80 || penang["restaurant_target_met"] != false {
		t.Fatal("Penang requires one thousand restaurants and eighty percent menu coverage", penang)
	}
}

func TestRegionalDiscoveryStoresActualFastFoodBranches(t *testing.T) {
	at := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	body := []byte(`[{"name":"KFC Example Branch, (OPERATOR SDN BHD)","address":"1 Jalan Example, 10300 Penang","comp_code":"KFC-TEST","lat":5.4,"lng":100.3,"expiry":"31/12/2027"}]`)
	rows, err := regionalListingRows(body, "https://example.com/listings", "Penang", at)
	if err != nil || len(rows) != 1 {
		t.Fatal("Real fast-food branches belong in the stored restaurant catalogue", rows, err)
	}
	links, err := regionalLinks([]byte(`<li><a href="/restoran/kfc-example">KFC Example Branch</a></li>`), "https://carimakanhalal.com/kawasan/pulau-pinang")
	if err != nil || len(links) != 1 {
		t.Fatal("Fast-food branch excluded from discovery links", links, err)
	}
}

func TestPublisherRegionalRequiresExplicitCategoryAndBranchEvidence(t *testing.T) {
	at := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	body := `<script type="application/ld+json">{"@type":"Restaurant","name":"Example Kitchen","address":{"streetAddress":"10 Jalan Example","addressLocality":"George Town","postalCode":"10300","addressRegion":"Pulau Pinang"},"geo":{"latitude":5.4,"longitude":100.3},"telephone":"60123456789"}</script><div><h3>Category</h3><a href="/MY/George-Town/160867/genre/193694197335994/Halal+Restaurant">Halal Restaurant</a></div><p>01/12/2026</p>`
	link := "https://www.foodyas.com/MY/George-Town/123456789012/Example-Kitchen"
	r, err := parsePublisherRegionalOutlet([]byte(body), link, "Penang", at)
	if err != nil || r == nil || str(r, "certificate_expires") != "" || str(r, "number") != "" || !strings.Contains(str(r, "claim"), "not verified halal certification") {
		t.Fatal("Publisher category must remain an attributed claim", r, err)
	}
	for _, edit := range []string{strings.ReplaceAll(body, "193694197335994", "999999"), body + "<p>Permanently closed</p>", strings.ReplaceAll(body, "10 Jalan Example", "Example Kitchen"), strings.ReplaceAll(body, "01/12/2026", "01/01/2023")} {
		if r, err := parsePublisherRegionalOutlet([]byte(edit), link, "Penang", at); err != nil || r != nil {
			t.Fatal("Unsupported branch accepted", r, err)
		}
	}
	for _, kind := range []string{"CafeOrCoffeeShop", "FastFoodRestaurant", "Bakery", "IceCreamShop"} {
		if r, e := parsePublisherRegionalOutlet([]byte(strings.ReplaceAll(body, `"@type":"Restaurant"`, `"@type":"`+kind+`"`)), link, "Penang", at); e != nil || r == nil {
			t.Fatal("Public food-service subtype rejected", kind, r, e)
		}
	}
	bio := strings.ReplaceAll(body, "193694197335994", "999999") + `<meta property="og:description" content="Example Kitchen is a halal restaurant with public dine-in service">`
	if r, e := parsePublisherRegionalOutlet([]byte(bio), link, "Penang", at, "Example Kitchen is a halal restaurant"); e != nil || r == nil || !strings.Contains(str(r, "source_kind"), "declaration") {
		t.Fatal("Reviewed scoped venue bio rejected", r, e)
	}
	for _, edit := range []string{strings.ReplaceAll(bio, "Example Kitchen is a halal restaurant", "Ingredients from a halal supplier"), strings.ReplaceAll(bio, "01/12/2026", ""), strings.ReplaceAll(bio, `"@type":"Restaurant"`, `"@type":"LocalBusiness"`), strings.ReplaceAll(bio, `"@type":"Restaurant"`, `"@type":"FoodEstablishment"`)} {
		if r, e := parsePublisherRegionalOutlet([]byte(edit), link, "Penang", at, "Example Kitchen is a halal restaurant"); e != nil || r != nil {
			t.Fatal("Unscoped, stale or non-food premise accepted", r, e)
		}
	}
	links, pages, err := publisherRegionalLinks([]byte(`<a href="/MY/George-Town/123456789012/Example-Kitchen">Example</a><a href="/MY/George-Town/160867/genre/193694197335994/Halal+Restaurant/2">2</a><a href="https://other.example/MY/A/123456789012/Bad">Bad</a>`), link)
	if err != nil || len(links) != 1 || len(pages) != 1 {
		t.Fatal(links, pages, err)
	}
}

func TestHHWTRegionalUsesExplicitSuitableDetailLabels(t *testing.T) {
	at := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	node := Row{"name": "Example Cafe", "address": "10 Jalan Example, 10300 George Town, Pulau Pinang", "latitude": 5.4, "longitude": 100.3, "dietary_status": []Row{{"name": "Halal certified"}}, "muslimFriendlyStatus": []Row{{"type_status": "Halal certified", "is_approved": false}}}
	parse := func() Row {
		b, _ := json.Marshal(Row{"status": 1, "data": node})
		r, e := parseHHWTRegionalOutlet(b, "https://www.havehalalwilltravel.com/halal-restaurants/detail/example", "Penang", at)
		if e != nil {
			t.Fatal(e)
		}
		return r
	}
	r := parse()
	if r == nil || str(r, "number") != "" || !strings.Contains(str(r, "claim"), "Publisher claim only") {
		t.Fatal(r)
	}
	for _, labels := range [][]Row{{{"name": "Vegetarian"}}, {{"name": "Halal certified"}, {"name": "Alcohol Served on Premise"}}, nil} {
		node["dietary_status"] = labels
		if r := parse(); r != nil {
			t.Fatal("Unsuitable or absent explicit halal evidence", r)
		}
	}
	node["dietary_status"] = []Row{{"name": "Muslim owned"}}
	node["is_business_closed"] = true
	if r := parse(); r != nil {
		t.Fatal("Closed branch accepted", r)
	}
}
