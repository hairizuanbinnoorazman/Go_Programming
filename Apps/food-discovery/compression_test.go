package main

import (
	"compress/gzip"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPublicBodyNegotiatesAndPreservesPayload(t *testing.T) {
	payload := strings.Repeat(`{"menu":"Chicken rice"}`, 1000)
	for _, accept := range []string{"", "br", "gzip;q=0", "gzip;q=bogus", "gzip;q=NaN", "gzip", "br, gzip;q=0.8"} {
		r := httptest.NewRequest("GET", "/digest.json", nil)
		r.Header.Set("Accept-Encoding", accept)
		w := httptest.NewRecorder()
		body, finish := publicBody(w, r)
		_, _ = io.WriteString(body, payload)
		finish()
		decoded := w.Body.Bytes()
		if accept == "gzip" || accept == "br, gzip;q=0.8" {
			if w.Header().Get("Content-Encoding") != "gzip" || len(decoded) >= len(payload) {
				t.Fatal("compression missing", accept)
			}
			reader, err := gzip.NewReader(w.Body)
			if err != nil {
				t.Fatal(err)
			}
			decoded, err = io.ReadAll(reader)
			_ = reader.Close()
			if err != nil {
				t.Fatal(err)
			}
		} else if w.Header().Get("Content-Encoding") != "" {
			t.Fatal("unexpected compression", accept)
		}
		if string(decoded) != payload {
			t.Fatal("payload changed", accept)
		}
		if w.Header().Get("Vary") != "Accept-Encoding" {
			t.Fatal("missing cache negotiation")
		}
	}
}
