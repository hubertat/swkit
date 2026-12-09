package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/hubertat/swkit/app"
)

// apiSchedulePreviewResponse is the body of GET /api/schedule/preview.
type apiSchedulePreviewResponse struct {
	// Occurrences are zero to three future fire instants, RFC 3339 with
	// the controller's UTC offset; never null.
	Occurrences []string `json:"occurrences"`
	// Zone is the controller zone's abbreviation now ("CET").
	Zone string `json:"zone"`
	// Note says why there are no occurrences: "expired", "no event on that
	// date", "none in the next 366 days", "none in the next 8 years" (or
	// "no location"); omitted otherwise.
	Note string `json:"note,omitempty"`
	// Now is the controller's clock reading the forecast was made from,
	// RFC 3339 with its UTC offset. A client judges whether the first
	// occurrence has passed from this plus its own elapsed time, never
	// from its own wall clock (which may disagree with the controller's).
	Now string `json:"now"`
}

// apiSchedulePreviewError is the body of a 400 or 503.
type apiSchedulePreviewError struct {
	Error string `json:"error"`
}

// handleApiSchedulePreview forecasts one schedule entry (CHG-002), read-only.
//
//	GET /api/schedule/preview?at=sunset-30m[&days=Mon,Fri|&date=12-24][&lat=52.2&lon=21.0]
//
// at is required; days is a comma-separated list of weekday codes (present
// but empty is an empty list, an error); date and days exclude each other;
// lat and lon go together (the location the editor shows, saved or not), and without
// them the active runtime location is used. Invalid input is a 400 with the
// shared validator's message; a query that does not decode (a malformed
// percent escape, for example) is a 400 too, never a forecast of what was
// left of it. A request that cannot get one of the provider's forecast
// slots within its short wait, or is cancelled, gets a 503.
func (ws *WebServer) handleApiSchedulePreview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	previewer, ok := ws.provider.(app.SchedulePreviewer)
	if !ok {
		writeSchedulePreview(w, http.StatusServiceUnavailable, apiSchedulePreviewError{Error: "schedule preview is not available on this server"})
		return
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		writeSchedulePreview(w, http.StatusBadRequest, apiSchedulePreviewError{Error: "malformed query: " + err.Error()})
		return
	}
	entry := app.ScheduleEntry{At: q.Get("at"), Date: q.Get("date")}
	if q.Has("days") {
		entry.Days = []string{}
		if v := strings.TrimSpace(q.Get("days")); v != "" {
			entry.Days = strings.Split(v, ",")
		}
	}
	draft, err := previewLocation(q.Has("lat"), q.Get("lat"), q.Has("lon"), q.Get("lon"))
	if err != nil {
		writeSchedulePreview(w, http.StatusBadRequest, apiSchedulePreviewError{Error: err.Error()})
		return
	}
	res, err := previewer.PreviewSchedule(r.Context(), entry, draft)
	switch {
	case errors.Is(err, app.ErrSchedulePreviewBusy), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		writeSchedulePreview(w, http.StatusServiceUnavailable, apiSchedulePreviewError{Error: err.Error()})
		return
	case err != nil:
		writeSchedulePreview(w, http.StatusBadRequest, apiSchedulePreviewError{Error: err.Error()})
		return
	}
	out := apiSchedulePreviewResponse{Occurrences: make([]string, 0, len(res.Occurrences)), Zone: res.Zone, Note: res.Note, Now: res.Now.Format(time.RFC3339)}
	for _, t := range res.Occurrences {
		out.Occurrences = append(out.Occurrences, t.Format(time.RFC3339))
	}
	writeSchedulePreview(w, http.StatusOK, out)
}

// previewLocation parses the optional draft location: both coordinates or
// neither (nil), each a number; range and pairing messages come from
// app.ValidateLocation.
func previewLocation(hasLat bool, lat string, hasLon bool, lon string) (*app.Location, error) {
	if !hasLat && !hasLon {
		return nil, nil
	}
	loc := &app.Location{}
	parse := func(field, s string) (*float64, error) {
		v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
		if err != nil {
			return nil, fmt.Errorf("Location.%s %q is not a number", field, s)
		}
		return &v, nil
	}
	var err error
	if hasLat {
		if loc.Latitude, err = parse("Latitude", lat); err != nil {
			return nil, err
		}
	}
	if hasLon {
		if loc.Longitude, err = parse("Longitude", lon); err != nil {
			return nil, err
		}
	}
	if errs := app.ValidateLocation(loc); len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return loc, nil
}

func writeSchedulePreview(w http.ResponseWriter, status int, resp any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(resp)
}
