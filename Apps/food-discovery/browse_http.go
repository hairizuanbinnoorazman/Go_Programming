package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type exportReader struct {
	ctx    context.Context
	store  Store
	chunks []string
	body   *bytes.Reader
}

func (reader *exportReader) Read(p []byte) (int, error) {
	for reader.body == nil || reader.body.Len() == 0 {
		if len(reader.chunks) == 0 {
			return 0, io.EOF
		}
		row, e := reader.store.Get(reader.ctx, "cache_chunks", reader.chunks[0])
		if e != nil {
			return 0, e
		}
		body, e := base64.StdEncoding.DecodeString(str(row, "body"))
		if e != nil {
			return 0, e
		}
		reader.body = bytes.NewReader(body)
		reader.chunks = reader.chunks[1:]
	}
	return reader.body.Read(p)
}
func serveDigestExport(ctx context.Context, s Store, w http.ResponseWriter, r *http.Request) error {
	snapshot, e := s.Get(ctx, "cache", "public-digest")
	if e != nil {
		http.Error(w, "Export is being prepared", http.StatusServiceUnavailable)
		return e
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("ETag", str(snapshot, "etag"))
	w.Header().Add("Vary", "Accept-Encoding")
	if r.Header.Get("If-None-Match") != "" && r.Header.Get("If-None-Match") == str(snapshot, "etag") {
		w.WriteHeader(http.StatusNotModified)
		return nil
	}
	reader := &exportReader{ctx: ctx, store: s, chunks: strings.Split(str(snapshot, "chunks"), ",")}
	// The stored export is already compressed. Decompress incrementally for
	// clients that do not accept gzip; neither path reconstructs the catalogue.
	if acceptsGzip(r) {
		w.Header().Set("Content-Encoding", "gzip")
		_, e = io.Copy(w, reader)
		return e
	}
	zipper, e := gzip.NewReader(reader)
	if e != nil {
		return e
	}
	defer zipper.Close()
	_, e = io.Copy(w, zipper)
	return e
}
func acceptsGzip(r *http.Request) bool {
	for _, entry := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		parts := strings.Split(entry, ";")
		if !strings.EqualFold(strings.TrimSpace(parts[0]), "gzip") {
			continue
		}
		quality := 1.0
		for _, parameter := range parts[1:] {
			key, value, found := strings.Cut(strings.TrimSpace(parameter), "=")
			if found && strings.EqualFold(key, "q") {
				n, err := strconv.ParseFloat(value, 64)
				if err != nil || !(n > 0 && n <= 1) {
					quality = 0
				} else {
					quality = n
				}
			}
		}
		if quality > 0 {
			return true
		}
	}
	return false
}

func browseHandler(s Store, reader browseReader, root string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) { fmt.Fprintln(w, "ok") })
	mux.HandleFunc("GET /api/catalogue", func(w http.ResponseWriter, r *http.Request) {
		query, e := parseBrowseQuery(r.URL.Query())
		if e != nil {
			http.Error(w, e.Error(), http.StatusBadRequest)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		page, e := reader.QueryBrowse(ctx, query)
		if e != nil {
			log.Printf("catalogue query failed: %v", e)
			http.Error(w, "Catalogue query temporarily unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "private, max-age=30")
		body, finish := publicBody(w, r)
		defer finish()
		_ = json.NewEncoder(body).Encode(page)
	})
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" && r.URL.Path != "/index.html" && r.URL.Path != "/digest.json" && r.URL.Path != "/events.ics" {
			http.NotFound(w, r)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
		defer cancel()
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "private, max-age=60")
		if r.URL.Path == "/digest.json" {
			if e := serveDigestExport(ctx, s, w, r); e != nil {
				log.Printf("saved export unavailable: %v", e)
			}
			return
		}
		meta, e := s.Get(ctx, "public_meta", "dashboard")
		if e != nil {
			http.Error(w, "Catalogue is being prepared", http.StatusServiceUnavailable)
			return
		}
		if r.URL.Path == "/events.ics" {
			w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
			fmt.Fprint(w, eventCalendar(rowSlice(meta["events"])))
			return
		}
		body, e := dashboard(meta, root)
		if e != nil {
			http.Error(w, "Dashboard template unavailable", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		out, finish := publicBody(w, r)
		defer finish()
		_, _ = out.Write(body)
	})
	return mux
}
