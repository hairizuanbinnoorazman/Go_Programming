package main

import (
	"compress/gzip"
	"io"
	"net/http"
	"strconv"
	"strings"
)

// Large shared menus repeat across outlets; compression keeps the expanded
// public catalogue inexpensive to transfer without changing the JSON schema.
func publicBody(w http.ResponseWriter, r *http.Request) (io.Writer, func()) {
	w.Header().Add("Vary", "Accept-Encoding")
	for _, entry := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		parts := strings.Split(entry, ";")
		if !strings.EqualFold(strings.TrimSpace(parts[0]), "gzip") {
			continue
		}
		quality := 1.0
		for _, parameter := range parts[1:] {
			key, value, found := strings.Cut(strings.TrimSpace(parameter), "=")
			if found && strings.EqualFold(key, "q") {
				parsed, err := strconv.ParseFloat(value, 64)
				if err != nil || !(parsed > 0 && parsed <= 1) {
					quality = 0
				} else {
					quality = parsed
				}
			}
		}
		if quality > 0 {
			writer, _ := gzip.NewWriterLevel(w, gzip.BestSpeed)
			w.Header().Set("Content-Encoding", "gzip")
			return writer, func() { _ = writer.Close() }
		}
	}
	return w, func() {}
}
