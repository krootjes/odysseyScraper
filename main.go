package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"odysseyScraper/internal/model"
	"odysseyScraper/internal/scraper"
)

const (
	defaultListenAddr = ":8080"
	defaultTTL        = 6 * time.Hour
	defaultMovieURL   = "https://www.imax.com/nl/nl/movie/the-odyssey"
)

var europeCountries = map[string]struct{}{
	"Albania":                {},
	"Andorra":                {},
	"Austria":                {},
	"Belgium":                {},
	"Bosnia and Herzegovina": {},
	"Bulgaria":               {},
	"Croatia":                {},
	"Cyprus":                 {},
	"Czech Republic":         {},
	"Czechia":                {},
	"Denmark":                {},
	"Estonia":                {},
	"Finland":                {},
	"France":                 {},
	"Germany":                {},
	"Greece":                 {},
	"Hungary":                {},
	"Iceland":                {},
	"Ireland":                {},
	"Italy":                  {},
	"Kosovo":                 {},
	"Latvia":                 {},
	"Liechtenstein":          {},
	"Lithuania":              {},
	"Luxembourg":             {},
	"Malta":                  {},
	"Moldova":                {},
	"Monaco":                 {},
	"Montenegro":             {},
	"Netherlands":            {},
	"North Macedonia":        {},
	"Norway":                 {},
	"Poland":                 {},
	"Portugal":               {},
	"Romania":                {},
	"San Marino":             {},
	"Serbia":                 {},
	"Slovakia":               {},
	"Slovenia":               {},
	"Spain":                  {},
	"Sweden":                 {},
	"Switzerland":            {},
	"United Kingdom":         {},
	"UK":                     {},
	"Vatican City":           {},
}

type Cache struct {
	mu        sync.RWMutex
	data      *model.MovieResponse
	expiresAt time.Time
	ttl       time.Duration
	scraper   scraper.Scraper
}

func NewCache(ttl time.Duration, scraper scraper.Scraper) *Cache {
	return &Cache{
		ttl:     ttl,
		scraper: scraper,
	}
}

func (c *Cache) Get(ctx context.Context) (*model.MovieResponse, error) {
	c.mu.RLock()
	if c.data != nil && time.Now().Before(c.expiresAt) {
		defer c.mu.RUnlock()
		return c.data, nil
	}
	c.mu.RUnlock()

	c.mu.Lock()
	defer c.mu.Unlock()

	if c.data != nil && time.Now().Before(c.expiresAt) {
		return c.data, nil
	}

	resp, err := c.scraper.Fetch(ctx)
	if err != nil {
		if c.data != nil {
			return c.data, nil
		}
		return nil, err
	}

	c.data = resp
	c.expiresAt = time.Now().Add(c.ttl)
	return c.data, nil
}

func (c *Cache) Refresh(ctx context.Context) (*model.MovieResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	resp, err := c.scraper.Fetch(ctx)
	if err != nil {
		if c.data != nil {
			return c.data, nil
		}
		return nil, err
	}

	c.data = resp
	c.expiresAt = time.Now().Add(c.ttl)
	return c.data, nil
}

func isEurope(country string) bool {
	_, ok := europeCountries[strings.TrimSpace(country)]
	return ok
}

func has70mm(formats []string) bool {
	for _, format := range formats {
		if strings.Contains(strings.ToLower(format), "70mm") {
			return true
		}
	}
	return false
}

func cloneMovieResponse(in *model.MovieResponse) *model.MovieResponse {
	if in == nil {
		return nil
	}

	out := &model.MovieResponse{
		Film:      in.Film,
		Source:    in.Source,
		UpdatedAt: in.UpdatedAt,
		Theaters:  make([]model.Theater, len(in.Theaters)),
	}

	for i, t := range in.Theaters {
		cloned := model.Theater{
			Name:               t.Name,
			City:               t.City,
			Country:            t.Country,
			Formats:            append([]string(nil), t.Formats...),
			TicketsAvailable:   t.TicketsAvailable,
			ShowtimesAvailable: t.ShowtimesAvailable,
			URL:                t.URL,
			NextShowtime:       t.NextShowtime,
			Showtimes:          make([]model.ShowtimeDay, len(t.Showtimes)),
		}

		for j, s := range t.Showtimes {
			cloned.Showtimes[j] = model.ShowtimeDay{
				Date:  s.Date,
				Times: append([]string(nil), s.Times...),
			}
		}

		out.Theaters[i] = cloned
	}

	return out
}

func filterTheaters(in []model.Theater, fn func(model.Theater) bool) []model.Theater {
	out := make([]model.Theater, 0, len(in))
	for _, t := range in {
		if fn(t) {
			out = append(out, t)
		}
	}
	return out
}

func sortTheaters(theaters []model.Theater) {
	slices.SortFunc(theaters, func(a, b model.Theater) int {
		if cmp := strings.Compare(a.Country, b.Country); cmp != 0 {
			return cmp
		}
		if cmp := strings.Compare(a.City, b.City); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.Name, b.Name)
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)

	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{
		"error": msg,
	})
}

func getenv(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func parseTTL(value string, fallback time.Duration) time.Duration {
	if strings.TrimSpace(value) == "" {
		return fallback
	}

	ttl, err := time.ParseDuration(value)
	if err != nil {
		log.Printf("invalid CACHE_TTL %q, using default %s", value, fallback)
		return fallback
	}

	return ttl
}

func loggingMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		log.Printf("%s %s %s", r.Method, r.URL.RequestURI(), time.Since(start))
	})
}

func pickScraper() scraper.Scraper {
	mode := strings.ToLower(getenv("SCRAPER_MODE", "imax"))
	movieURL := getenv("MOVIE_URL", defaultMovieURL)

	switch mode {
	case "stub":
		log.Println("using stub scraper")
		return &scraper.StubScraper{}
	default:
		log.Printf("using IMAX scraper for %s", movieURL)
		return scraper.NewIMAXScraper(movieURL)
	}
}

func main() {
	listenAddr := getenv("LISTEN_ADDR", defaultListenAddr)
	cacheTTL := parseTTL(os.Getenv("CACHE_TTL"), defaultTTL)

	cache := NewCache(cacheTTL, pickScraper())

	mux := http.NewServeMux()

	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"status": "ok",
		})
	})

	mux.HandleFunc("/api/v1/odyssey", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
		defer cancel()

		data, err := cache.Get(ctx)
		if err != nil {
			writeError(w, http.StatusBadGateway, "failed to fetch movie data: "+err.Error())
			return
		}

		writeJSON(w, http.StatusOK, data)
	})

	mux.HandleFunc("/api/v1/odyssey/refresh", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
		defer cancel()

		data, err := cache.Refresh(ctx)
		if err != nil {
			writeError(w, http.StatusBadGateway, "failed to refresh movie data: "+err.Error())
			return
		}

		writeJSON(w, http.StatusOK, data)
	})

	mux.HandleFunc("/api/v1/odyssey/europe", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
		defer cancel()

		data, err := cache.Get(ctx)
		if err != nil {
			writeError(w, http.StatusBadGateway, "failed to fetch movie data: "+err.Error())
			return
		}

		resp := cloneMovieResponse(data)
		resp.Theaters = filterTheaters(resp.Theaters, func(t model.Theater) bool {
			return isEurope(t.Country)
		})
		sortTheaters(resp.Theaters)

		writeJSON(w, http.StatusOK, resp)
	})

	mux.HandleFunc("/api/v1/odyssey/70mm", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
		defer cancel()

		data, err := cache.Get(ctx)
		if err != nil {
			writeError(w, http.StatusBadGateway, "failed to fetch movie data: "+err.Error())
			return
		}

		scope := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("scope")))
		if scope == "" {
			scope = "global"
		}

		resp := cloneMovieResponse(data)

		switch scope {
		case "global":
			resp.Theaters = filterTheaters(resp.Theaters, func(t model.Theater) bool {
				return has70mm(t.Formats)
			})
		case "europe":
			resp.Theaters = filterTheaters(resp.Theaters, func(t model.Theater) bool {
				return isEurope(t.Country) && has70mm(t.Formats)
			})
		default:
			writeError(w, http.StatusBadRequest, "invalid scope, use global or europe")
			return
		}

		sortTheaters(resp.Theaters)
		writeJSON(w, http.StatusOK, resp)
	})

	server := &http.Server{
		Addr:              listenAddr,
		Handler:           loggingMiddleware(mux),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		log.Printf("listening on %s", listenAddr)
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("server failed: %v", err)
		}
	}()

	stopCh := make(chan os.Signal, 1)
	signal.Notify(stopCh, syscall.SIGINT, syscall.SIGTERM)
	<-stopCh

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	log.Println("shutting down")
	if err := server.Shutdown(ctx); err != nil {
		log.Printf("shutdown error: %v", err)
	}
}