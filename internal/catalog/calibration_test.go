package catalog

import (
	"testing"
	"time"
)

func ts(value string) time.Time {
	t, err := time.Parse(time.RFC3339, value)
	if err != nil {
		panic(err)
	}
	return t
}

func TestPutCalibrationStoresAndReplaces(t *testing.T) {
	c := New()
	cal := Calibration{
		Reader: "N27-front", Start: ts("2026-01-01T00:00:00+08:00"),
		End: ts("2026-03-01T00:00:00+08:00"), OffsetSeconds: 30,
	}
	if err := c.PutCalibration(cal); err != nil {
		t.Fatalf("publish calibration: %v", err)
	}
	stored := c.Calibrations["N27-front"][0]
	if want := ts("2025-12-31T16:00:00Z"); !stored.Start.Equal(want) || !stored.End.Equal(ts("2026-02-28T16:00:00Z")) {
		t.Fatalf("interval normalized to UTC: %+v", stored)
	}

	// Equal reader and start replace the record instead of adding a second one.
	cal.OffsetSeconds = 45
	if err := c.PutCalibration(cal); err != nil {
		t.Fatalf("replace calibration: %v", err)
	}
	if history := c.Calibrations["N27-front"]; len(history) != 1 || history[0].OffsetSeconds != 45 {
		t.Fatalf("expected replacement, got %+v", history)
	}
}

func TestPutCalibrationRejectsInvalidAndOverlapping(t *testing.T) {
	c := New()
	base := Calibration{
		Reader: "N27-front", Start: ts("2026-01-01T00:00:00Z"),
		End: ts("2026-02-01T00:00:00Z"), OffsetSeconds: 30,
	}
	if err := c.PutCalibration(base); err != nil {
		t.Fatalf("seed calibration: %v", err)
	}
	cases := map[string]Calibration{
		"missing reader": {Start: base.Start, End: base.End},
		"empty interval": {Reader: "N27-front", Start: base.Start, End: base.Start},
		"inverted interval": {
			Reader: "N27-front", Start: base.End, End: base.Start,
		},
		"offset at bound": {
			Reader: "N27-front", Start: base.Start, End: base.End,
			OffsetSeconds: maxDriftSeconds,
		},
		"overlaps left": {
			Reader: "N27-front", Start: ts("2025-12-31T00:00:00Z"),
			End: ts("2026-01-02T00:00:00Z"),
		},
		"overlaps right": {
			Reader: "N27-front", Start: ts("2026-01-31T00:00:00Z"),
			End: ts("2026-03-01T00:00:00Z"),
		},
	}
	for name, bad := range cases {
		if err := c.PutCalibration(bad); err == nil {
			t.Errorf("%s: expected rejection", name)
		}
	}

	// Abutting intervals are allowed because the boundary is half-open.
	next := Calibration{
		Reader: "N27-front", Start: ts("2026-02-01T00:00:00Z"),
		End: ts("2026-03-01T00:00:00Z"), OffsetSeconds: -10,
	}
	if err := c.PutCalibration(next); err != nil {
		t.Fatalf("abutting interval: %v", err)
	}
	// Different readers keep independent histories and may share intervals.
	other := base
	other.Reader = "S42-front"
	if err := c.PutCalibration(other); err != nil {
		t.Fatalf("independent reader history: %v", err)
	}
}

func TestOccurrenceHalfOpenInterval(t *testing.T) {
	c := New()
	if err := c.PutCalibration(Calibration{
		Reader: "N27-front", Start: ts("2026-01-01T00:00:00Z"),
		End: ts("2026-02-01T00:00:00Z"), OffsetSeconds: 30,
	}); err != nil {
		t.Fatal(err)
	}
	if err := c.PutCalibration(Calibration{
		Reader: "N27-front", Start: ts("2026-02-01T00:00:00Z"),
		End: ts("2026-03-01T00:00:00Z"), OffsetSeconds: -15,
	}); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name       string
		reader     string
		raw        time.Time
		want       time.Time
		calibrated bool
	}{
		{"unknown reader", "S42-front", ts("2026-01-15T00:00:00Z"), time.Time{}, false},
		{"before first interval", "N27-front", ts("2025-12-31T23:59:59Z"), time.Time{}, false},
		{"inside first interval adds offset", "N27-front", ts("2026-01-15T00:00:00Z"), ts("2026-01-15T00:00:30Z"), true},
		{"boundary belongs to later interval", "N27-front", ts("2026-02-01T00:00:00Z"), ts("2026-01-31T23:59:45Z"), true},
		{"after last interval", "N27-front", ts("2026-03-01T00:00:00Z"), time.Time{}, false},
	}
	for _, tc := range cases {
		got, ok := c.Occurrence(tc.reader, tc.raw)
		if ok != tc.calibrated {
			t.Errorf("%s: calibrated=%v, want %v", tc.name, ok, tc.calibrated)
			continue
		}
		if ok && !got.Equal(tc.want) {
			t.Errorf("%s: corrected time %s, want %s", tc.name, got, tc.want)
		}
	}
}

func TestOccurrenceNilHistoryIsSafe(t *testing.T) {
	var c Catalog
	if _, ok := c.Occurrence("N27-front", ts("2026-01-15T00:00:00Z")); ok {
		t.Fatal("nil catalog must report no calibration")
	}
}
