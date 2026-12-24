package main

import "testing"

func TestPublicEvidenceResolvesAliasesAndRemovesInactiveReferences(t *testing.T) {
	active := []Row{{"key": "public", "name": "Public Cafe", "city": "Penang", "address": "1 Road", "alias_outlet_keys": []string{"reviewed-duplicate"}}}
	menus := []Row{{"id": "mixed", "names": []string{"Public Cafe"}, "outlet_keys": []string{"reviewed-duplicate", "factory"}, "currency": "MYR"}, {"id": "inactive-only", "names": []string{"Factory Canteen"}, "outlet_keys": []string{"factory"}, "currency": "MYR"}, {"id": "valid-shared", "scope": "shared", "names": []string{"Public Cafe"}, "outlet_keys": []string{"factory"}, "currency": "MYR"}, {"id": "curated", "names": []string{"Curated Cafe"}, "currency": "SGD"}}
	ratings := []Row{{"id": "rated", "city": "Penang", "outlet_keys": []string{"reviewed-duplicate", "factory"}}, {"id": "inactive", "city": "Penang", "outlet_keys": []string{"factory"}}, {"id": "other-market", "city": "Singapore", "outlet_keys": []string{"public"}}}
	gotMenus, gotRatings := publicCatalogueEvidence(active, menus, ratings, []Row{{"name": "Curated Cafe", "city": "Singapore", "address": "1 Street", "halal_eligible": true, "public_access": true, "halal_evidence": "https://operator.example/halal", "public_access_evidence": "https://operator.example/visit"}})
	if len(gotMenus) != 3 || len(gotRatings) != 1 {
		t.Fatal(gotMenus, gotRatings)
	}
	if keys := asStrings(gotMenus[0]["outlet_keys"]); len(keys) != 1 || keys[0] != "public" {
		t.Fatal(gotMenus)
	}
	if keys := asStrings(gotRatings[0]["outlet_keys"]); len(keys) != 1 || keys[0] != "public" {
		t.Fatal(gotRatings)
	}
	if len(asStrings(gotMenus[1]["outlet_keys"])) != 0 || len(asStrings(menus[0]["outlet_keys"])) != 2 {
		t.Fatal("public projection changed source observations", menus, gotMenus)
	}
}

func TestStandaloneCuratedRequiresHalalAndPublicReview(t *testing.T) {
	row := Row{"name": "Reviewed Cafe", "city": "Penang", "address": "1 Public Street", "halal_eligible": true, "public_access": true, "halal_evidence": "https://operator.example/halal", "public_access_evidence": "https://operator.example/visit"}
	if !publicCuratedRestaurant(row) {
		t.Fatal("Reviewed public halal branch omitted")
	}
	for _, field := range []string{"halal_eligible", "public_access", "halal_evidence", "public_access_evidence", "address"} {
		held := clone(row)
		delete(held, field)
		if publicCuratedRestaurant(held) {
			t.Fatal("Incomplete standalone review admitted", field)
		}
	}
	row["excluded_reason"] = "Unresolved branch identity"
	if publicCuratedRestaurant(row) {
		t.Fatal("Held branch admitted")
	}
}
