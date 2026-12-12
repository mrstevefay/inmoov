package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sync"
	"time"
)

// Weather from Open-Meteo: free, no key. Failure just means the robot
// does not know the weather.
type Weather struct {
	mu      sync.Mutex
	town    string
	lat     float64
	lon     float64
	place   string
	summary string
	fetched time.Time
	failed  time.Time
}

var wxClient = &http.Client{Timeout: 6 * time.Second}

func getJSON(u string, v any) error {
	resp, err := wxClient.Get(u)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(v)
}

func wxWords(code int) string {
	switch {
	case code == 0:
		return "clear"
	case code <= 2:
		return "partly cloudy"
	case code == 3:
		return "overcast"
	case code == 45 || code == 48:
		return "foggy"
	case code >= 51 && code <= 57:
		return "drizzle"
	case code >= 61 && code <= 67:
		return "rain"
	case code >= 71 && code <= 77:
		return "snow"
	case code >= 80 && code <= 82:
		return "showers"
	case code >= 85 && code <= 86:
		return "snow showers"
	case code >= 95:
		return "thunderstorms"
	}
	return "mixed"
}

// Summary returns one line for the robot's briefing, or "" if unknown.
func (w *Weather) Summary(town string) string {
	if town == "" {
		town = "Dublin"
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if time.Since(w.failed) < 5*time.Minute {
		return w.summary // do not make him wait on a service that is down
	}
	if w.town != town {
		w.town, w.place, w.summary, w.fetched = town, "", "", time.Time{}
		var g struct {
			Results []struct {
				Name      string  `json:"name"`
				Admin1    string  `json:"admin1"`
				Country   string  `json:"country"`
				Latitude  float64 `json:"latitude"`
				Longitude float64 `json:"longitude"`
			} `json:"results"`
		}
		if getJSON("https://geocoding-api.open-meteo.com/v1/search?count=1&language=en&name="+url.QueryEscape(town), &g) == nil && len(g.Results) > 0 {
			r := g.Results[0]
			w.lat, w.lon = r.Latitude, r.Longitude
			w.place = r.Name + ", " + r.Country
		}
	}
	if w.place == "" {
		w.town = "" // try the lookup again later
		w.failed = time.Now()
		return ""
	}
	if time.Since(w.fetched) < 30*time.Minute && w.summary != "" {
		return w.summary
	}
	var f struct {
		Current struct {
			Temp   float64 `json:"temperature_2m"`
			Feels  float64 `json:"apparent_temperature"`
			Code   int     `json:"weather_code"`
			Wind   float64 `json:"wind_speed_10m"`
			Precip float64 `json:"precipitation"`
		} `json:"current"`
		Daily struct {
			Max  []float64 `json:"temperature_2m_max"`
			Min  []float64 `json:"temperature_2m_min"`
			Rain []float64 `json:"precipitation_probability_max"`
			Code []int     `json:"weather_code"`
		} `json:"daily"`
	}
	u := fmt.Sprintf("https://api.open-meteo.com/v1/forecast?latitude=%.4f&longitude=%.4f&current=temperature_2m,apparent_temperature,precipitation,weather_code,wind_speed_10m&daily=temperature_2m_max,temperature_2m_min,precipitation_probability_max,weather_code&timezone=auto&forecast_days=2", w.lat, w.lon)
	if getJSON(u, &f) != nil {
		w.failed = time.Now()
		return w.summary
	}
	s := fmt.Sprintf("Weather in %s right now: %s, %.0f°C (feels like %.0f), wind %.0f km/h.", w.place, wxWords(f.Current.Code), f.Current.Temp, f.Current.Feels, f.Current.Wind)
	d := f.Daily
	if len(d.Max) >= 2 && len(d.Min) >= 2 && len(d.Rain) >= 2 && len(d.Code) >= 2 {
		s += fmt.Sprintf(" Today: %s, %.0f to %.0f°C, %.0f%% chance of rain. Tomorrow: %s, %.0f to %.0f°C, %.0f%% chance of rain.",
			wxWords(d.Code[0]), d.Min[0], d.Max[0], d.Rain[0], wxWords(d.Code[1]), d.Min[1], d.Max[1], d.Rain[1])
	}
	w.summary, w.fetched = s, time.Now()
	return s
}
