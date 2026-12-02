// Package catalog resolves vehicle runs and reader station codes.
package catalog

import (
	"errors"
	"fmt"
	"slices"
	"sort"
	"time"
)

var operatingZone = time.FixedZone("UTC+08", 8*60*60)

type Alias struct {
	Code string    `json:"code"`
	Stop string    `json:"stop"`
	From time.Time `json:"from"`
}

type Run struct {
	ID      string    `json:"id"`
	Route   string    `json:"route"`
	Carrier string    `json:"carrier"`
	Vehicle string    `json:"vehicle"`
	Start   time.Time `json:"start"`
	End     time.Time `json:"end"`
	Stops   []string  `json:"stops"`
}

// Calibration records a registered clock drift for one offline reader. The
// half-open interval [Start, End) is expressed in the reader's own (raw)
// device time; taps sampled inside it are shifted by OffsetSeconds exactly
// once to obtain the corrected occurrence time.
type Calibration struct {
	Reader        string    `json:"reader"`
	Start         time.Time `json:"start"`
	End           time.Time `json:"end"`
	OffsetSeconds int64     `json:"offset_seconds"`
}

type Catalog struct {
	Aliases      map[string][]Alias       `json:"aliases"`
	Runs         map[string]Run           `json:"runs"`
	Calibrations map[string][]Calibration `json:"calibrations"`
}

const maxDriftSeconds = 24 * 60 * 60

func New() Catalog {
	return Catalog{
		Aliases:      make(map[string][]Alias),
		Runs:         make(map[string]Run),
		Calibrations: make(map[string][]Calibration),
	}
}

func ServiceDay(at time.Time) string {
	return at.In(operatingZone).Add(-4 * time.Hour).Format(time.DateOnly)
}

func (r Run) Position(stop string) int {
	return slices.Index(r.Stops, stop)
}

func (c *Catalog) PutAlias(a Alias) error {
	if a.Code == "" || a.Stop == "" || a.From.IsZero() {
		return errors.New("code, stop and effective time are required")
	}
	a.From = a.From.UTC()
	history := c.Aliases[a.Code]
	i := sort.Search(len(history), func(i int) bool { return !history[i].From.Before(a.From) })
	if i < len(history) && history[i].From.Equal(a.From) {
		history[i] = a
	} else {
		history = slices.Insert(history, i, a)
	}
	c.Aliases[a.Code] = history
	return nil
}

func (c Catalog) Resolve(code string, at time.Time) (string, bool) {
	history := c.Aliases[code]
	i := sort.Search(len(history), func(i int) bool { return history[i].From.After(at) })
	if i == 0 {
		return "", false
	}
	return history[i-1].Stop, true
}

func (c *Catalog) PutRun(r Run) error {
	if r.ID == "" || r.Route == "" || r.Carrier == "" || r.Vehicle == "" ||
		r.Start.IsZero() || !r.End.After(r.Start) || len(r.Stops) < 2 || len(r.Stops) > 500 {
		return errors.New("run requires identity, route, carrier, vehicle, increasing times and 2–500 stops")
	}
	seen := make(map[string]bool, len(r.Stops))
	for _, stop := range r.Stops {
		if stop == "" || seen[stop] {
			return fmt.Errorf("invalid or repeated stop %q", stop)
		}
		seen[stop] = true
	}
	r.Start, r.End = r.Start.UTC(), r.End.UTC()
	r.Stops = slices.Clone(r.Stops)
	c.Runs[r.ID] = r
	return nil
}

// PutCalibration publishes or replaces a reader's drift correction for one
// raw sampling interval. Equal reader and start identify the record, mirroring
// alias publication. Intervals of one reader must not overlap.
func (c *Catalog) PutCalibration(cal Calibration) error {
	if cal.Reader == "" || cal.Start.IsZero() || cal.End.IsZero() {
		return errors.New("reader and a raw sampling interval are required")
	}
	if !cal.End.After(cal.Start) {
		return errors.New("calibration interval end must be after its start")
	}
	if cal.OffsetSeconds <= -maxDriftSeconds || cal.OffsetSeconds >= maxDriftSeconds {
		return errors.New("clock offset must stay within one day in seconds")
	}
	cal.Start, cal.End = cal.Start.UTC(), cal.End.UTC()
	history := c.Calibrations[cal.Reader]
	i := sort.Search(len(history), func(i int) bool { return !history[i].Start.Before(cal.Start) })
	replacing := i < len(history) && history[i].Start.Equal(cal.Start)
	// When replacing, index i holds the old record; otherwise i is the
	// insertion slot and history[i] is the right neighbour.
	left, right := i-1, i
	if replacing {
		right = i + 1
	}
	if left >= 0 && cal.Start.Before(history[left].End) {
		return errors.New("calibration intervals for one reader must not overlap")
	}
	if right < len(history) && cal.End.After(history[right].Start) {
		return errors.New("calibration intervals for one reader must not overlap")
	}
	if replacing {
		history[i] = cal
	} else {
		history = slices.Insert(history, i, cal)
	}
	c.Calibrations[cal.Reader] = history
	return nil
}

// Occurrence applies the calibration whose raw half-open interval contains
// the device time. The bool reports whether the reader has a registered
// correction for that sample; raw itself is returned when the offset is zero.
func (c Catalog) Occurrence(reader string, raw time.Time) (time.Time, bool) {
	history := c.Calibrations[reader]
	i := sort.Search(len(history), func(i int) bool { return history[i].Start.After(raw) })
	if i == 0 || !raw.Before(history[i-1].End) {
		return time.Time{}, false
	}
	return raw.Add(time.Duration(history[i-1].OffsetSeconds) * time.Second), true
}
