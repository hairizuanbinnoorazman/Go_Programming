package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestDirectoryAndMenuCertificateMatching(t *testing.T) {
	body := []byte(`[{"name":"Cafe","address":"A","number":"CERT1","scheme":"Eating Establishment","type":"Restaurant"},{"name":"Kitchen","address":"B","number":"CERT2","scheme":"Food Preparation Area","type":"Central Kitchen"}]`)
	rows, e := directoryRows(body, "https://example.com/directory", "2026-12-23")
	if e != nil || len(rows) != 1 {
		t.Fatal(rows, e)
	}
	outlets := []Row{}
	for _, r := range rows {
		outlets = append(outlets, r)
	}
	places := []Row{{"id": "one", "name": "Different presentation name", "halalCert": "CERT1", "url": "https://example.com/cafe", "menu": "## Mains\n- Chicken Rice — $5.50\n- Fish Soup — $6.00"}, {"id": "two", "halalCert": "OTHER", "url": "https://example.com/other", "menu": "- Wrong dish — $8"}, {"id": "placeholder", "halalCert": "CERT1", "url": "https://example.com/placeholder", "menu": "No published price list found yet."}}
	menus, e := publicMenuRows(places, outlets, "2026-12-23")
	if e != nil || len(menus) != 1 {
		t.Fatal(menus, e)
	}
	menuRows := []Row{}
	for _, r := range menus {
		menuRows = append(menuRows, r)
	}
	restaurants := []Row{{"name": "Cafe", "outlet_key": "CERT1|a"}, {"name": "Cafe", "outlet_key": "CERT9|b"}}
	attachMenus(restaurants, menuRows)
	if len(asRows(restaurants[0]["menu_items"])) != 2 || len(asRows(restaurants[1]["menu_items"])) != 0 {
		t.Fatal(restaurants)
	}
	c := coverageReport(restaurants)
	if c["percent"] != float64(50) || c["additional_outlets_needed"] != 1 {
		t.Fatal(c)
	}
}

func TestDownloadedCataloguePreview(t *testing.T) {
	root := os.Getenv("FOOD_CATALOGUE_FIXTURES")
	if root == "" {
		t.Skip("set FOOD_CATALOGUE_FIXTURES to downloaded public data directory")
	}
	ctx := context.Background()
	s := newMemory()
	if e := importSeed(ctx, s, "seed.json"); e != nil {
		t.Fatal(e)
	}
	body, e := os.ReadFile(filepath.Join(root, "food-discovery-halal_establishments.json"))
	if e != nil {
		t.Fatal(e)
	}
	rows, e := directoryRows(body, "https://raw.githubusercontent.com/zootato/singapore-halal-establishments/main/halal_establishments.json", now())
	if e != nil {
		t.Fatal(e)
	}
	if e = writeCatalogueRows(ctx, s, "outlets", rows); e != nil {
		t.Fatal(e)
	}
	outlets, _ := s.List(ctx, "outlets")
	files, e := filepath.Glob(filepath.Join(root, "food-discovery-menu-pages", "*.json"))
	if e != nil {
		t.Fatal(e)
	}
	all := map[string]Row{}
	for _, file := range files {
		b, e := os.ReadFile(file)
		if e != nil {
			t.Fatal(e)
		}
		var page struct {
			Places []Row `json:"places"`
		}
		if e = json.Unmarshal(b, &page); e != nil {
			t.Fatal(e)
		}
		menus, e := publicMenuRows(page.Places, outlets, now())
		if e != nil {
			t.Fatal(e)
		}
		for key, r := range menus {
			all[key] = r
		}
	}
	if e = writeCatalogueRows(ctx, s, "menus", all); e != nil {
		t.Fatal(e)
	}
	data, e := collect(ctx, s, ".")
	if e != nil {
		t.Fatal(e)
	}
	b, _ := json.Marshal(data["coverage"])
	t.Log(string(b), "outlets", len(outlets), "menus", len(all))
	if out := os.Getenv("FOOD_SOURCE_PREVIEW"); out != "" {
		if e = render(ctx, s, ".", out); e != nil {
			t.Fatal(e)
		}
	}
}
