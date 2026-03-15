package scraper

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"

	"odyssey-imax-api/internal/model"
)

type Scraper interface {
	Fetch(ctx context.Context) (*model.MovieResponse, error)
}

type IMAXScraper struct {
	MovieURL   string
	HTTPClient *http.Client
}

func NewIMAXScraper(movieURL string) *IMAXScraper {
	return &IMAXScraper{
		MovieURL: movieURL,
		HTTPClient: &http.Client{
			Timeout: 30 * time.Second,
		},
	}
}

func (s *IMAXScraper) Fetch(ctx context.Context) (*model.MovieResponse, error) {
	if strings.TrimSpace(s.MovieURL) == "" {
		return nil, errors.New("movie url is required")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.MovieURL, nil)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}

	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; odyssey-imax-api/1.0)")
	req.Header.Set("Accept", "text/html,application/xhtml+xml")

	resp, err := s.HTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch movie page: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, fmt.Errorf("unexpected status code: %d", resp.StatusCode)
	}

	htmlBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}

	html := string(htmlBytes)

	doc, err := goquery.NewDocumentFromReader(strings.NewReader(html))
	if err != nil {
		return nil, fmt.Errorf("parse html: %w", err)
	}

	blobs := collectJSONBlobs(doc, html)
	theaters := extractTheatersFromBlobs(blobs, s.MovieURL)

	if len(theaters) == 0 {
		return nil, errors.New("no theaters extracted from IMAX page")
	}

	sortTheaters(theaters)

	return &model.MovieResponse{
		Film:      extractFilmTitle(doc, html),
		Source:    "imax",
		UpdatedAt: time.Now(),
		Theaters:  theaters,
	}, nil
}

func extractFilmTitle(doc *goquery.Document, html string) string {
	title := strings.TrimSpace(doc.Find("title").First().Text())
	if title != "" {
		title = strings.ReplaceAll(title, "Movie Tickets & Showtimes Near You", "")
		title = strings.ReplaceAll(title, "| IMAX", "")
		title = strings.TrimSpace(title)
		title = strings.Trim(title, "-| ")
		if title != "" {
			return title
		}
	}

	re := regexp.MustCompile(`(?i)<title>\s*([^<]+?)\s*</title>`)
	if m := re.FindStringSubmatch(html); len(m) > 1 {
		return strings.TrimSpace(m[1])
	}

	return "The Odyssey"
}

func collectJSONBlobs(doc *goquery.Document, html string) []string {
	var blobs []string

	doc.Find("script").Each(func(_ int, sel *goquery.Selection) {
		scriptType, _ := sel.Attr("type")
		text := strings.TrimSpace(sel.Text())
		if text == "" {
			return
		}

		if scriptType == "application/ld+json" || looksLikeJSON(text) || containsUsefulKeywords(text) {
			blobs = append(blobs, text)
		}
	})

	// Pak ook generieke inline objecten mee zoals:
	// window.__DATA__ = {...}
	// __NEXT_DATA__ = {...}
	reObjects := []*regexp.Regexp{
		regexp.MustCompile(`(?s)window\.__[A-Z0-9_]+\s*=\s*(\{.*?\});`),
		regexp.MustCompile(`(?s)__NEXT_DATA__"\s*:\s*(\{.*?\})`),
	}

	for _, re := range reObjects {
		matches := re.FindAllStringSubmatch(html, -1)
		for _, m := range matches {
			if len(m) > 1 && strings.TrimSpace(m[1]) != "" {
				blobs = append(blobs, strings.TrimSpace(m[1]))
			}
		}
	}

	return dedupeStrings(blobs)
}

func looksLikeJSON(s string) bool {
	s = strings.TrimSpace(s)
	return (strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}")) ||
		(strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]"))
}

func containsUsefulKeywords(s string) bool {
	s = strings.ToLower(s)
	keywords := []string{
		"showtime",
		"showtimes",
		"theatre",
		"theater",
		"cinema",
		"ticket",
		"tickets",
		"70mm",
		"imax",
		"location",
		"venue",
		"odyssey",
	}
	for _, k := range keywords {
		if strings.Contains(s, k) {
			return true
		}
	}
	return false
}

func extractTheatersFromBlobs(blobs []string, defaultURL string) []model.Theater {
	var theaters []model.Theater

	for _, blob := range blobs {
		var data any
		if err := json.Unmarshal([]byte(blob), &data); err != nil {
			continue
		}

		found := walkForTheaters(data, defaultURL)
		theaters = append(theaters, found...)
	}

	theaters = normalizeAndMergeTheaters(theaters)
	return theaters
}

func walkForTheaters(node any, defaultURL string) []model.Theater {
	var out []model.Theater

	switch v := node.(type) {
	case map[string]any:
		if t, ok := parseTheaterCandidate(v, defaultURL); ok {
			out = append(out, t)
		}
		for _, child := range v {
			out = append(out, walkForTheaters(child, defaultURL)...)
		}
	case []any:
		for _, item := range v {
			out = append(out, walkForTheaters(item, defaultURL)...)
		}
	}

	return out
}

func parseTheaterCandidate(m map[string]any, defaultURL string) (model.Theater, bool) {
	name := firstString(
		getString(m, "name"),
		getString(m, "theatreName"),
		getString(m, "theaterName"),
		getString(m, "cinemaName"),
		getString(m, "venueName"),
	)

	city := firstString(
		getString(m, "city"),
		getNestedString(m, "address", "addressLocality"),
		getNestedString(m, "location", "city"),
	)

	country := firstString(
		getString(m, "country"),
		getNestedString(m, "address", "addressCountry"),
		getNestedString(m, "location", "country"),
	)

	formats := collectStrings(
		getAny(m, "formats"),
		getAny(m, "format"),
		getAny(m, "experience"),
		getAny(m, "experiences"),
	)

	showtimes := parseShowtimes(m)
	nextShowtime := computeNextShowtime(showtimes)

	url := firstString(
		getString(m, "url"),
		getString(m, "bookingUrl"),
		getString(m, "ticketUrl"),
		defaultURL,
	)

	ticketsAvailable := getBoolish(m, "ticketsAvailable") ||
		getBoolish(m, "hasTickets") ||
		getBoolish(m, "onSale") ||
		len(showtimes) > 0

	showtimesAvailable := getBoolish(m, "showtimesAvailable") || len(showtimes) > 0

	if name == "" {
		return model.Theater{}, false
	}

	// Kandidaten zonder stad/land én zonder showtimes/formats zijn meestal geen bioscooprecords.
	if city == "" && country == "" && len(showtimes) == 0 && len(formats) == 0 {
		return model.Theater{}, false
	}

	return model.Theater{
		Name:               name,
		City:               city,
		Country:            country,
		Formats:            dedupeStrings(formats),
		TicketsAvailable:   ticketsAvailable,
		ShowtimesAvailable: showtimesAvailable,
		URL:                url,
		Showtimes:          showtimes,
		NextShowtime:       nextShowtime,
	}, true
}

func parseShowtimes(m map[string]any) []model.ShowtimeDay {
	// Ondersteunt beide vormen:
	// 1. "showtimes": [{"date":"2026-07-17","times":["19:00","22:30"]}]
	// 2. losse showtime entries met startDate / startTime / date / time
	candidates := []any{
		getAny(m, "showtimes"),
		getAny(m, "sessions"),
		getAny(m, "performances"),
		getAny(m, "screenings"),
	}

	type row struct {
		date string
		time string
	}
	var rows []row

	for _, candidate := range candidates {
		list, ok := candidate.([]any)
		if !ok {
			continue
		}

		for _, item := range list {
			obj, ok := item.(map[string]any)
			if !ok {
				continue
			}

			date := firstString(
				getString(obj, "date"),
				getString(obj, "showDate"),
				datePart(getString(obj, "startDate")),
				datePart(getString(obj, "startsAt")),
			)

			// Als de array al "times" bevat, direct overnemen.
			if rawTimes := collectStrings(getAny(obj, "times")); len(rawTimes) > 0 && date != "" {
				for _, t := range rawTimes {
					rows = append(rows, row{date: date, time: normalizeTime(t)})
				}
				continue
			}

			timeVal := firstString(
				getString(obj, "time"),
				getString(obj, "showTime"),
				timePart(getString(obj, "startTime")),
				timePart(getString(obj, "startDate")),
				timePart(getString(obj, "startsAt")),
			)

			if date != "" && timeVal != "" {
				rows = append(rows, row{date: date, time: normalizeTime(timeVal)})
			}
		}
	}

	grouped := map[string][]string{}
	for _, r := range rows {
		if r.date == "" || r.time == "" {
			continue
		}
		grouped[r.date] = append(grouped[r.date], r.time)
	}

	var out []model.ShowtimeDay
	for date, times := range grouped {
		times = dedupeStrings(times)
		slices.Sort(times)
		out = append(out, model.ShowtimeDay{
			Date:  date,
			Times: times,
		})
	}

	slices.SortFunc(out, func(a, b model.ShowtimeDay) int {
		return strings.Compare(a.Date, b.Date)
	})

	return out
}

func computeNextShowtime(days []model.ShowtimeDay) string {
	now := time.Now()
	candidates := make([]time.Time, 0)

	for _, day := range days {
		for _, hhmm := range day.Times {
			ts, err := parseDateTime(day.Date, hhmm)
			if err != nil {
				continue
			}
			if ts.After(now) {
				candidates = append(candidates, ts)
			}
		}
	}

	if len(candidates) == 0 {
		return ""
	}

	slices.SortFunc(candidates, func(a, b time.Time) int {
		if a.Before(b) {
			return -1
		}
		if a.After(b) {
			return 1
		}
		return 0
	})

	return candidates[0].Format(time.RFC3339)
}

func parseDateTime(date, hhmm string) (time.Time, error) {
	layouts := []string{
		"2006-01-02 15:04",
		"2006-01-02 15:04:05",
		"2006-01-02T15:04",
		"2006-01-02T15:04:05",
	}
	for _, layout := range layouts {
		if t, err := time.ParseInLocation(layout, date+" "+hhmm, time.Local); err == nil {
			return t, nil
		}
		if t, err := time.ParseInLocation(layout, date+"T"+hhmm, time.Local); err == nil {
			return t, nil
		}
	}
	return time.Time{}, errors.New("invalid date/time")
}

func normalizeAndMergeTheaters(in []model.Theater) []model.Theater {
	type key struct {
		name    string
		city    string
		country string
	}

	index := map[key]int{}
	out := make([]model.Theater, 0, len(in))

	for _, t := range in {
		k := key{
			name:    strings.ToLower(strings.TrimSpace(t.Name)),
			city:    strings.ToLower(strings.TrimSpace(t.City)),
			country: strings.ToLower(strings.TrimSpace(t.Country)),
		}

		if pos, ok := index[k]; ok {
			existing := out[pos]
			existing.Formats = dedupeStrings(append(existing.Formats, t.Formats...))
			existing.Showtimes = mergeShowtimeDays(existing.Showtimes, t.Showtimes)
			existing.TicketsAvailable = existing.TicketsAvailable || t.TicketsAvailable
			existing.ShowtimesAvailable = existing.ShowtimesAvailable || t.ShowtimesAvailable
			if existing.URL == "" {
				existing.URL = t.URL
			}
			if existing.NextShowtime == "" {
				existing.NextShowtime = t.NextShowtime
			}
			out[pos] = existing
			continue
		}

		t.Formats = dedupeStrings(t.Formats)
		t.Showtimes = mergeShowtimeDays(nil, t.Showtimes)
		out = append(out, t)
		index[k] = len(out) - 1
	}

	return out
}

func mergeShowtimeDays(a, b []model.ShowtimeDay) []model.ShowtimeDay {
	byDate := map[string][]string{}

	for _, d := range a {
		byDate[d.Date] = append(byDate[d.Date], d.Times...)
	}
	for _, d := range b {
		byDate[d.Date] = append(byDate[d.Date], d.Times...)
	}

	out := make([]model.ShowtimeDay, 0, len(byDate))
	for date, times := range byDate {
		times = dedupeStrings(times)
		slices.Sort(times)
		out = append(out, model.ShowtimeDay{
			Date:  date,
			Times: times,
		})
	}

	slices.SortFunc(out, func(x, y model.ShowtimeDay) int {
		return strings.Compare(x.Date, y.Date)
	})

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

func getAny(m map[string]any, key string) any {
	for k, v := range m {
		if strings.EqualFold(k, key) {
			return v
		}
	}
	return nil
}

func getString(m map[string]any, key string) string {
	v := getAny(m, key)
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case fmt.Stringer:
		return strings.TrimSpace(x.String())
	default:
		return ""
	}
}

func getNestedString(m map[string]any, parent, child string) string {
	v := getAny(m, parent)
	obj, ok := v.(map[string]any)
	if !ok {
		return ""
	}
	return getString(obj, child)
}

func getBoolish(m map[string]any, key string) bool {
	v := getAny(m, key)
	switch x := v.(type) {
	case bool:
		return x
	case string:
		x = strings.TrimSpace(strings.ToLower(x))
		return x == "true" || x == "yes" || x == "1"
	case float64:
		return x != 0
	default:
		return false
	}
}

func collectStrings(values ...any) []string {
	var out []string

	for _, value := range values {
		switch v := value.(type) {
		case string:
			if strings.TrimSpace(v) != "" {
				out = append(out, strings.TrimSpace(v))
			}
		case []string:
			for _, s := range v {
				if strings.TrimSpace(s) != "" {
					out = append(out, strings.TrimSpace(s))
				}
			}
		case []any:
			for _, item := range v {
				if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
					out = append(out, strings.TrimSpace(s))
				}
			}
		}
	}

	return out
}

func firstString(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func datePart(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if len(s) >= 10 {
		return s[:10]
	}
	return ""
}

func timePart(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}

	re := regexp.MustCompile(`\b(\d{1,2}:\d{2})\b`)
	if m := re.FindStringSubmatch(s); len(m) > 1 {
		return m[1]
	}
	return ""
}

func normalizeTime(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	re := regexp.MustCompile(`^(\d{1,2}):(\d{2})$`)
	m := re.FindStringSubmatch(s)
	if len(m) != 3 {
		return s
	}
	h := m[1]
	if len(h) == 1 {
		h = "0" + h
	}
	return h + ":" + m[2]
}

func dedupeStrings(in []string) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		key := strings.ToLower(s)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, s)
	}
	return out
}