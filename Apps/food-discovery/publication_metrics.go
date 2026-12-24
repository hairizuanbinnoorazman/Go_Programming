package main

import (
	"encoding/json"
	"log"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"
)

func logPublicationUsage(phase string, started time.Time, successful bool) {
	var memory runtime.MemStats
	runtime.ReadMemStats(&memory)
	row := Row{"phase": phase, "successful": successful, "elapsed_seconds": time.Since(started).Seconds(), "heap_alloc_mib": float64(memory.HeapAlloc) / (1024 * 1024), "heap_system_mib": float64(memory.Sys) / (1024 * 1024)}
	if body, err := os.ReadFile("/proc/self/status"); err == nil {
		for _, line := range strings.Split(string(body), "\n") {
			fields := strings.Fields(line)
			if len(fields) >= 2 && fields[0] == "VmHWM:" {
				if kib, err := strconv.ParseFloat(fields[1], 64); err == nil {
					row["peak_rss_mib"] = kib / 1024
				}
			}
		}
	}
	if body, err := json.Marshal(row); err == nil {
		log.Print(string(body))
	}
}
