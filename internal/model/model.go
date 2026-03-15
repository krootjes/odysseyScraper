package model

import "time"

type ShowtimeDay struct {
	Date  string   `json:"date"`
	Times []string `json:"times"`
}

type Theater struct {
	Name               string        `json:"name"`
	City               string        `json:"city"`
	Country            string        `json:"country"`
	Formats            []string      `json:"formats"`
	TicketsAvailable   bool          `json:"tickets_available"`
	ShowtimesAvailable bool          `json:"showtimes_available"`
	URL                string        `json:"url,omitempty"`
	Showtimes          []ShowtimeDay `json:"showtimes"`
	NextShowtime       string        `json:"next_showtime,omitempty"`
}

type MovieResponse struct {
	Film      string    `json:"film"`
	Source    string    `json:"source"`
	UpdatedAt time.Time `json:"updated_at"`
	Theaters  []Theater `json:"theaters"`
}