package httpapi_test

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"fareweave/internal/catalog"
	"fareweave/internal/events"
	"fareweave/internal/httpapi"
)

type calibrationDesk struct {
	h    http.Handler
	file string
}

func newCalibrationDesk(t *testing.T) calibrationDesk {
	t.Helper()
	file := filepath.Join(t.TempDir(), "state.json")
	return calibrationDesk{h: httpapi.New(open(t, file), fixedNow), file: file}
}

func (d calibrationDesk) restart(t *testing.T) {
	t.Helper()
	d.h = httpapi.New(open(t, d.file), fixedNow)
}

func (d calibrationDesk) put(t *testing.T, path string, body any) {
	t.Helper()
	payload, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	request(t, d.h, step{Method: "PUT", Path: path, Body: payload}, http.StatusNoContent)
}

func (d calibrationDesk) tap(t *testing.T, body events.Tap, want int) events.Assignment {
	t.Helper()
	payload, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return parse[events.Assignment](t, request(t, d.h, step{
		Method: "POST", Path: "/taps", Body: payload,
	}, want))
}

func driftTap() events.Tap {
	return events.Tap{
		ID: "edge-board", Card: "card-9", RunID: "R-edge", Vehicle: "N27",
		Reader: "N27-front", Code: "dock-n",
		At:   timeParse("2026-01-15T03:19:50Z"),
		Kind: events.Board,
		Paid: 200,
	}
}

func timeParse(value string) time.Time {
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		panic(err)
	}
	return parsed
}

func TestClockDriftCalibrationLifecycle(t *testing.T) {
	d := newCalibrationDesk(t)
	d.put(t, "/catalog/aliases", catalog.Alias{
		Code: "dock-n", Stop: "north", From: timeParse("2025-01-01T00:00:00Z"),
	})
	d.put(t, "/catalog/runs", catalog.Run{
		ID: "R-edge", Route: "N7", Carrier: "alder", Vehicle: "N27",
		Start: timeParse("2026-01-15T03:20:00Z"), End: timeParse("2026-01-15T04:00:00Z"),
		Stops: []string{"north", "quay", "junction"},
	})
	tap := driftTap()

	// Before registration the reader is an uncalibrated clock.
	unregistered := d.tap(t, tap, http.StatusCreated)
	check(t, "uncalibrated issue", unregistered.Issue, "uncalibrated_clock")
	check(t, "raw retained while uncalibrated", unregistered.Tap.At, tap.At.UTC())
	if !unregistered.OccurredAt.IsZero() {
		t.Fatalf("no corrected time before calibration: %+v", unregistered)
	}

	// Registering the slow clock (+30s) corrects 03:19:50 to 03:20:20,
	// moving the same raw evidence inside the run.
	d.put(t, "/catalog/calibrations", catalog.Calibration{
		Reader: "N27-front", Start: timeParse("2026-01-01T00:00:00Z"),
		End: timeParse("2026-02-01T00:00:00Z"), OffsetSeconds: 30,
	})
	corrected := d.tap(t, tap, http.StatusOK)
	check(t, "replay status issue", corrected.Issue, "")
	check(t, "corrected position", corrected.Position, 0)
	check(t, "corrected occurrence", corrected.OccurredAt, timeParse("2026-01-15T03:20:20Z"))
	check(t, "raw device time preserved", corrected.Tap.At, tap.At.UTC())

	// Repeated retransmission is identical evidence and never double-applies
	// the offset.
	replay := d.tap(t, tap, http.StatusOK)
	check(t, "replay corrected occurrence", replay.OccurredAt, corrected.OccurredAt)
	check(t, "replay raw time", replay.Tap.At, tap.At.UTC())

	// Restarting the process recomputes the same boundary from raw evidence.
	d.restart(t)
	restarted := parse[events.Assignment](t, request(t, d.h, step{
		Method: "GET", Path: "/taps/edge-board",
	}, http.StatusOK))
	check(t, "restart occurrence", restarted.OccurredAt, corrected.OccurredAt)
	check(t, "restart raw time", restarted.Tap.At, tap.At.UTC())
	check(t, "restart assignment", restarted.Position, 0)
}

func TestClockDriftRecalibrationFlipsBoundary(t *testing.T) {
	d := newCalibrationDesk(t)
	d.put(t, "/catalog/aliases", catalog.Alias{
		Code: "dock-n", Stop: "north", From: timeParse("2025-01-01T00:00:00Z"),
	})
	d.put(t, "/catalog/runs", catalog.Run{
		ID: "R-edge", Route: "N7", Carrier: "alder", Vehicle: "N27",
		Start: timeParse("2026-01-15T03:20:00Z"), End: timeParse("2026-01-15T04:00:00Z"),
		Stops: []string{"north", "quay", "junction"},
	})
	d.put(t, "/catalog/calibrations", catalog.Calibration{
		Reader: "N27-front", Start: timeParse("2026-01-01T00:00:00Z"),
		End: timeParse("2026-02-01T00:00:00Z"), OffsetSeconds: 30,
	})
	tap := driftTap()
	first := d.tap(t, tap, http.StatusCreated)
	check(t, "inside with +30s", first.Issue, "")

	// Re-register the same interval with a smaller drift: the raw sample now
	// corrects to 03:20:00, still inside. Then shrink it below the boundary.
	d.put(t, "/catalog/calibrations", catalog.Calibration{
		Reader: "N27-front", Start: timeParse("2026-01-01T00:00:00Z"),
		End: timeParse("2026-02-01T00:00:00Z"), OffsetSeconds: 10,
	})
	exact := parse[events.Assignment](t, request(t, d.h, step{
		Method: "GET", Path: "/taps/edge-board",
	}, http.StatusOK))
	check(t, "exact run start", exact.OccurredAt, timeParse("2026-01-15T03:20:00Z"))
	check(t, "exact boundary issue", exact.Issue, "")

	d.put(t, "/catalog/calibrations", catalog.Calibration{
		Reader: "N27-front", Start: timeParse("2026-01-01T00:00:00Z"),
		End: timeParse("2026-02-01T00:00:00Z"), OffsetSeconds: 0,
	})
	outside := parse[events.Assignment](t, request(t, d.h, step{
		Method: "GET", Path: "/taps/edge-board",
	}, http.StatusOK))
	check(t, "recalibrated outside run", outside.Issue, "outside_run")
	check(t, "raw still untouched", outside.Tap.At, tap.At.UTC())

	// A restart recomputes the flipped boundary deterministically.
	d.restart(t)
	again := parse[events.Assignment](t, request(t, d.h, step{
		Method: "GET", Path: "/taps/edge-board",
	}, http.StatusOK))
	check(t, "restart keeps flipped boundary", again.Issue, "outside_run")
	check(t, "restart occurrence", again.OccurredAt, timeParse("2026-01-15T03:19:50Z"))
}

func TestClockDriftCorrectedServiceDay(t *testing.T) {
	d := newCalibrationDesk(t)
	d.put(t, "/catalog/aliases", catalog.Alias{
		Code: "dock-n", Stop: "north", From: timeParse("2025-01-01T00:00:00Z"),
	})
	// The run starts at 04:00 +08 on Jan 15, i.e. 20:00 UTC on Jan 14.
	d.put(t, "/catalog/runs", catalog.Run{
		ID: "R-day", Route: "N7", Carrier: "alder", Vehicle: "N27",
		Start: timeParse("2026-01-14T20:00:00Z"), End: timeParse("2026-01-14T20:40:00Z"),
		Stops: []string{"north", "quay"},
	})
	d.put(t, "/catalog/calibrations", catalog.Calibration{
		Reader: "N27-front", Start: timeParse("2026-01-01T00:00:00Z"),
		End: timeParse("2026-02-01T00:00:00Z"), OffsetSeconds: 600,
	})
	tap := events.Tap{
		ID: "midnight-board", Card: "card-1", RunID: "R-day", Vehicle: "N27",
		Reader: "N27-front", Code: "dock-n",
		At: timeParse("2026-01-14T20:05:00Z"), Kind: events.Board, Paid: 100,
	}
	// Raw 04:05 +08 on Jan 15 shifts ten minutes forward to 04:15; both fall
	// on service day Jan 15 under the 04:00 cutoff.
	assigned := d.tap(t, tap, http.StatusCreated)
	check(t, "service day after correction", assigned.ServiceDay, "2026-01-15")

	// Pull the raw sample just before the 04:00 cutoff: raw 03:55 +08 would be
	// service day Jan 14, but +10 minutes moves it to 04:05 and service day Jan 15.
	tap.ID = "cutoff-board"
	tap.At = timeParse("2026-01-14T19:55:00Z")
	cutoff := d.tap(t, tap, http.StatusCreated)
	check(t, "cutoff corrected occurrence", cutoff.OccurredAt, timeParse("2026-01-14T20:05:00Z"))
	check(t, "service day flips on corrected time", cutoff.ServiceDay, "2026-01-15")
}

func TestClockDriftRejectsOverlappingIntervals(t *testing.T) {
	d := newCalibrationDesk(t)
	body := func(start, end string, offset int64) []byte {
		payload, err := json.Marshal(catalog.Calibration{
			Reader: "N27-front", Start: timeParse(start), End: timeParse(end),
			OffsetSeconds: offset,
		})
		if err != nil {
			t.Fatal(err)
		}
		return payload
	}
	request(t, d.h, step{
		Method: "PUT", Path: "/catalog/calibrations",
		Body: body("2026-01-01T00:00:00Z", "2026-02-01T00:00:00Z", 30),
	}, http.StatusNoContent)
	request(t, d.h, step{
		Method: "PUT", Path: "/catalog/calibrations",
		Body: body("2026-01-15T00:00:00Z", "2026-03-01T00:00:00Z", 10),
	}, http.StatusBadRequest)
	// The ledger must not record the rejected calibration.
	state, err := open(t, d.file).Read()
	if err != nil {
		t.Fatal(err)
	}
	history := state.Catalog.Calibrations["N27-front"]
	if len(history) != 1 || history[0].OffsetSeconds != 30 {
		t.Fatalf("rejected calibration must not be stored: %+v", history)
	}
}
