package scraper

import (
	"context"
	"time"

	"odysseyScraper/internal/model"
)

type StubScraper struct{}

func (s *StubScraper) Fetch(ctx context.Context) (*model.MovieResponse, error) {
	now := time.Now()

	return &model.MovieResponse{
		Film:      "The Odyssey",
		Source:    "imax",
		UpdatedAt: now,
		Theaters: []model.Theater{
			{
				Name:               "BFI IMAX",
				City:               "London",
				Country:            "United Kingdom",
				Formats:            []string{"IMAX 70mm"},
				TicketsAvailable:   true,
				ShowtimesAvailable: true,
				URL:                "https://www.imax.com/nl/nl/movie/the-odyssey",
				Showtimes: []model.ShowtimeDay{
					{Date: "2026-07-17", Times: []string{"19:00", "22:30"}},
					{Date: "2026-07-18", Times: []string{"14:00", "18:30", "22:00"}},
				},
				NextShowtime: "2026-07-17T19:00:00+01:00",
			},
			{
				Name:               "IMAX Flora",
				City:               "Prague",
				Country:            "Czech Republic",
				Formats:            []string{"IMAX 70mm"},
				TicketsAvailable:   true,
				ShowtimesAvailable: true,
				URL:                "https://www.imax.com/nl/nl/movie/the-odyssey",
				Showtimes: []model.ShowtimeDay{
					{Date: "2026-07-17", Times: []string{"20:00"}},
					{Date: "2026-07-18", Times: []string{"16:00", "20:00"}},
				},
				NextShowtime: "2026-07-17T20:00:00+02:00",
			},
			{
				Name:               "Pathé Arena IMAX",
				City:               "Amsterdam",
				Country:            "Netherlands",
				Formats:            []string{"IMAX Laser"},
				TicketsAvailable:   false,
				ShowtimesAvailable: false,
				URL:                "https://www.imax.com/nl/nl/movie/the-odyssey",
				Showtimes:          []model.ShowtimeDay{},
			},
		},
	}, nil
}