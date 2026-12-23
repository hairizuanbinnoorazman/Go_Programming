package main

import (
	"strings"
	"testing"
	"time"
)

func TestEventParsingAndExpiry(t *testing.T) {
	body := []byte(`<html><script type="application/ld+json">{"@graph":[{"@type":"Event","name":"Salam Fest","startDate":"2026-12-25T10:00:00+08:00","endDate":"2026-12-27T22:00:00+08:00","location":{"name":"Singapore EXPO Hall 5B","address":{"streetAddress":"1 Expo Drive","addressCountry":"SG"}},"isAccessibleForFree":true}]}</script></html>`)
	rows, e := parseEventPage(body, "https://example.com/event")
	if e != nil || len(rows) != 1 {
		t.Fatalf("%v %v", rows, e)
	}
	at, _ := parseTime("2026-12-23T12:00:00+08:00")
	if got := upcomingEvents(append(rows, rows...), at); len(got) != 1 {
		t.Fatal(got)
	}
	class := clone(rows[0])
	class["name"] = "A Little Taste of Watercolor Food Illustration Class"
	if len(upcomingEvents([]Row{class}, at)) != 0 {
		t.Fatal("food art class included as bazaar")
	}
	classBody := strings.Replace(string(body), "Salam Fest", str(class, "name"), 1)
	if classes, _ := parseEventPage([]byte(classBody), "https://example.com/class"); len(classes) != 0 {
		t.Fatal("art class collected", classes)
	}
	after, _ := parseTime("2026-12-28T00:00:00+08:00")
	if len(upcomingEvents(rows, after)) != 0 {
		t.Fatal("ended event retained")
	}
	cancelled := strings.Replace(string(body), `"name":"Salam Fest"`, `"eventStatus":"https://schema.org/EventCancelled","name":"Salam Fest"`, 1)
	rows, _ = parseEventPage([]byte(cancelled), "https://example.com/event")
	if len(rows) != 1 || len(upcomingEvents(rows, at)) != 0 {
		t.Fatal("cancellation not persisted/hidden")
	}
	foreign := strings.Replace(string(body), `"SG"`, `"MY"`, 1)
	rows, _ = parseEventPage([]byte(foreign), "https://example.com/event")
	if len(rows) != 0 {
		t.Fatal("foreign event assigned Singapore")
	}
}
func TestCalendarDatesAndEscaping(t *testing.T) {
	s := eventCalendar([]Row{{"url": "https://example.com/event", "name": "Fair, Food; Fun\nExtra", "venue": "Expo", "start": "2026-12-25", "end": "2026-12-27"}})
	for _, want := range []string{"DTSTART;VALUE=DATE:20261225", "DTEND;VALUE=DATE:20261228", `SUMMARY:Fair\, Food\; Fun\nExtra`} {
		if !strings.Contains(s, want) {
			t.Fatalf("missing %s in %s", want, s)
		}
	}
	if strings.Contains(s, "VALARM") {
		t.Fatal("unsolicited alarm")
	}
}
func TestSeasonalAnnouncementRequiresDatedLimitedFood(t *testing.T) {
	chain := FastFoodSource{ID: "burger-king", Name: "Burger King", Market: "Singapore"}
	at, _ := parseTime("2026-12-23T00:00:00Z")
	body := `<h1>Burger King introduces Gouda Burgers</h1><article>A festive limited-time food menu in Singapore available while stocks last.</article><script type="application/ld+json">{"@type":"NewsArticle","datePublished":"2026-11-10T00:00:00Z"}</script>`
	r, ok := seasonalAnnouncement([]byte(body), "https://example.com/burger", chain, "Singapore", at)
	if !ok || str(r, "start") != "" || str(r, "announced") == "" {
		t.Fatal(r, ok)
	}
	for _, bad := range []string{strings.Replace(body, "in Singapore", "in Malaysia", 1), strings.Replace(body, "2026-11-10", "2026-01-10", 1), strings.Replace(body, "A festive limited-time food menu in Singapore available while stocks last.", "Our permanent new menu.", 1), strings.Replace(body, "introduces Gouda Burgers", "offers 20% off burgers", 1)} {
		if _, ok := seasonalAnnouncement([]byte(bad), "https://example.com/burger", chain, "Singapore", at); ok {
			t.Fatal("accepted ineligible offer", bad)
		}
	}
	row := Row{"chain": "Burger King", "chain_id": "burger-king", "market": "Singapore", "city": "Singapore", "item": "Gouda", "reason": "Limited run", "url": "https://example.com", "evidence": "publisher_report", "checked": at.Format(time.RFC3339), "announced": "2026-01-01"}
	rows, e := seasonalRecords([]Row{row}, at)
	if e != nil || len(rows) != 0 {
		t.Fatal("a new check extended undated offer", rows, e)
	}
}
