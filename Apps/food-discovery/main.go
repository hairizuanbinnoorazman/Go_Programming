package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

func handler(s Store, root string) http.Handler {
	mux := http.NewServeMux()
	var mu sync.Mutex
	var cached Row
	var expires time.Time
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprintln(w, "ok")
	})
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" && r.URL.Path != "/index.html" && r.URL.Path != "/digest.json" && r.URL.Path != "/events.ics" {
			http.NotFound(w, r)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
		defer cancel()
		mu.Lock()
		defer mu.Unlock()
		if cached == nil || time.Now().After(expires) {
			data, e := collect(ctx, s, root)
			if e != nil {
				log.Printf("dashboard read failed: %v", e)
				http.Error(w, "Dashboard temporarily unavailable", http.StatusServiceUnavailable)
				return
			}
			cached = data
			expires = time.Now().Add(time.Minute)
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "private, max-age=60")
		if r.URL.Path == "/events.ics" {
			w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
			fmt.Fprint(w, eventCalendar(asRows(cached["events"])))
			return
		}
		if r.URL.Path == "/digest.json" {
			w.Header().Set("Content-Type", "application/json")
			body, finish := publicBody(w, r)
			defer finish()
			_ = json.NewEncoder(body).Encode(cached)
			return
		}
		b, e := dashboard(cached, root)
		if e != nil {
			http.Error(w, "Dashboard template unavailable", 500)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		body, finish := publicBody(w, r)
		defer finish()
		_, _ = body.Write(b)
	})
	return mux
}
func serve(ctx context.Context, s Store, root string) error {
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	server := &http.Server{Addr: ":" + port, Handler: handler(s, root), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 35 * time.Second, IdleTimeout: 60 * time.Second}
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_ = server.Shutdown(c)
		case <-done:
		}
	}()
	log.Printf("Listening on :%s", port)
	e := server.ListenAndServe()
	if errors.Is(e, http.ErrServerClosed) {
		return nil
	}
	return e
}
func run() error {
	command := "serve"
	args := os.Args[1:]
	if len(args) > 0 {
		command = args[0]
		args = args[1:]
	}
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	root := flags.String("root", ".", "configuration directory")
	file := flags.String("file", "", "input file")
	config := flags.String("config", "", "sources configuration")
	out := flags.String("out", ".", "offline export directory")
	if e := flags.Parse(args); e != nil {
		return e
	}
	switch command {
	case "serve", "refresh", "render", "import-evidence", "import-seed", "import-menus", "refresh-menus", "refresh-fast-food", "refresh-catalogue", "refresh-discovery", "import-catalogue", "refresh-regional", "refresh-ratings", "probe":
	default:
		return fmt.Errorf("unknown command %q; use serve, refresh, render, import-evidence, import-seed, import-menus, refresh-menus, refresh-fast-food, refresh-catalogue or probe", command)
	}
	if flags.NArg() > 0 {
		return errors.New("unexpected positional arguments")
	}
	if (command == "import-evidence" || command == "import-menus" || command == "import-catalogue") && *file == "" {
		return errors.New("--file is required")
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	s, e := newStore(ctx)
	if e != nil {
		return e
	}
	defer s.Close()

	if command == "refresh-ratings" || command == "import-catalogue" || command == "refresh-regional" || command == "refresh-discovery" || command == "refresh" || command == "import-seed" || command == "import-evidence" || command == "import-menus" || command == "probe" || command == "refresh-menus" || command == "refresh-fast-food" || command == "refresh-catalogue" {
		bounded, stop := context.WithTimeout(ctx, 10*time.Minute)
		defer stop()
		ctx = bounded
		release, e := s.acquireLease(ctx)
		if e != nil {
			return e
		}
		defer release()
	}
	switch command {
	case "serve":
		return serve(ctx, s, *root)
	case "import-catalogue":
		if e = importCatalogue(ctx, s, *file); e != nil {
			return e
		}
		return render(ctx, s, *root, *out)
	case "refresh-ratings":
		if e = refreshRatings(ctx, s, *root); e != nil {
			return e
		}
		return render(ctx, s, *root, *out)
	case "refresh-regional":
		if e = refreshRegional(ctx, s, *root); e != nil {
			return e
		}
		return render(ctx, s, *root, *out)
	case "import-menus":
		if e = importMenus(ctx, s, *file); e != nil {
			return e
		}
		return render(ctx, s, *root, *out)
	case "refresh-discovery":
		if e = refreshDiscovery(ctx, s, *root); e != nil {
			return e
		}
		return render(ctx, s, *root, *out)
	case "refresh-catalogue":
		c, e := readConfig(filepath.Join(*root, "sources.json"))
		if e != nil {
			return e
		}
		if e = refreshDirectory(ctx, s, c); e != nil {
			return e
		}
		if e = refreshPublicMenus(ctx, s, c); e != nil {
			return e
		}
		return render(ctx, s, *root, *out)
	case "import-seed":
		if *file == "" {
			*file = filepath.Join(*root, "seed.json")
		}
		return importSeed(ctx, s, *file)
	case "import-evidence":
		if e = importEvidence(ctx, s, *file); e != nil {
			return e
		}
		return render(ctx, s, *root, *out)
	case "refresh-menus", "refresh-fast-food":
		c, e := readConfig(filepath.Join(*root, "sources.json"))
		if e != nil {
			return e
		}
		if command == "refresh-fast-food" {
			e = refreshFastFood(ctx, s, *root, c.Hours)
		} else {
			e = refreshMenus(ctx, s, *root, c.Hours)
		}
		if e != nil {
			return e
		}
		return render(ctx, s, *root, *out)
	case "refresh":
		if *config == "" {
			*config = filepath.Join(*root, "sources.json")
		}
		c, e := readConfig(*config)
		if e != nil {
			return e
		}
		if e = refreshDirectory(ctx, s, c); e != nil {
			return e
		}
		if e = refreshPublicMenus(ctx, s, c); e != nil {
			return e
		}
		if e = refresh(ctx, s, c); e != nil {
			return e
		}
		if e = refreshMenus(ctx, s, *root, c.Hours); e != nil {
			return e
		}
		if e = refreshFastFood(ctx, s, *root, c.Hours); e != nil {
			return e
		}
		if e = refreshSeasonal(ctx, s, *root, c.Hours); e != nil {
			return e
		}
		if e = refreshEvents(ctx, s, *root, c.Hours); e != nil {
			return e
		}
		return render(ctx, s, *root, *out)
	case "probe":
		f := newFetcher(s, 0)
		n, total, _, e := f.muis(ctx, "ramen")
		if e == nil {
			fmt.Printf("MUIS ramen: %d / %d observations\n", n, total)
		}
		return e
	default:
		return render(ctx, s, *root, *out)
	}
}
func main() {
	if e := run(); e != nil {
		log.Print(e)
		os.Exit(1)
	}
}
