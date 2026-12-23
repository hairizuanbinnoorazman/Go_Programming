package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestMenuImportRejectsWrongOutletsBeforeWriting(t *testing.T) {
	s := newMemory()
	ctx := context.Background()
	_ = s.Put(ctx, "outlets", "CERT|a", Row{"key": "CERT|a"}, false)
	r := Row{"id": "photo-menu", "names": []string{"Cafe"}, "outlet_keys": []string{"CERT|a"}, "url": "https://example.com/menu", "photo_url": "https://example.com/photo", "checked": now(), "source_kind": "OCR of public menu photo", "partial": true, "items": []Row{{"name": "Chicken Rice", "price": "$5", "currency": "SGD", "url": "https://example.com/menu"}, {"name": "Fish Soup", "price": "$6", "currency": "SGD", "url": "https://example.com/menu"}}}
	bad := clone(r)
	bad["id"] = "bad"
	bad["outlet_keys"] = []string{"OTHER|b"}
	path := filepath.Join(t.TempDir(), "menus.json")
	b, _ := json.Marshal([]Row{r, bad})
	_ = os.WriteFile(path, b, 0600)
	if importMenus(ctx, s, path) == nil {
		t.Fatal("unknown outlet accepted")
	}
	menus, _ := s.List(ctx, "menus")
	if len(menus) != 0 {
		t.Fatal("wrote before validation completed")
	}
	b, _ = json.Marshal([]Row{r})
	_ = os.WriteFile(path, b, 0600)
	if e := importMenus(ctx, s, path); e != nil {
		t.Fatal(e)
	}
	if e := importMenus(ctx, s, path); e != nil {
		t.Fatal(e)
	}
	menus, _ = s.List(ctx, "menus")
	if len(menus) != 1 {
		t.Fatal("reimport duplicated a source")
	}
}
