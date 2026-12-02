package events

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"fareweave/internal/catalog"
)

func eventTime(value string) time.Time {
	t, err := time.Parse(time.RFC3339, value)
	if err != nil {
		panic(err)
	}
	return t
}

func calibratedCatalog(t *testing.T) catalog.Catalog {
	t.Helper()
	c := catalog.New()
	if err := c.PutAlias(catalog.Alias{
		Code: "dock-n", Stop: "north", From: eventTime("2025-01-01T00:00:00Z"),
	}); err != nil {
		t.Fatal(err)
	}
	if err := c.PutAlias(catalog.Alias{
		Code: "dock-n", Stop: "north-relocated", From: eventTime("2026-01-16T00:00:00Z"),
	}); err != nil {
		t.Fatal(err)
	}
	if err := c.PutRun(catalog.Run{
		ID: "R1", Route: "N7", Carrier: "alder", Vehicle: "N27",
		Start: eventTime("2026-01-15T03:20:00Z"), End: eventTime("2026-01-15T04:00:00Z"),
		Stops: []string{"north", "quay", "junction"},
	}); err != nil {
		t.Fatal(err)
	}
	// N27's clock runs 30 seconds slow: corrected time = raw + 30s.
	if err := c.PutCalibration(catalog.Calibration{
		Reader: "N27-front", Start: eventTime("2026-01-01T00:00:00Z"),
		End: eventTime("2026-02-01T00:00:00Z"), OffsetSeconds: 30,
	}); err != nil {
		t.Fatal(err)
	}
	return c
}

func sampleTap(rawAt string) Tap {
	return Tap{
		ID: "t1", Card: "c1", RunID: "R1", Vehicle: "N27",
		Reader: "N27-front", Code: "dock-n", At: eventTime(rawAt), Kind: Board, Paid: 100,
	}
}

func TestAssignReportsUncalibratedClock(t *testing.T) {
	c := calibratedCatalog(t)
	tap := sampleTap("2026-01-15T03:30:00Z")
	tap.Reader = "rogue-reader"
	a := Assign(c, tap)
	if a.Issue != "uncalibrated_clock" || !a.OccurredAt.IsZero() {
		t.Fatalf("expected uncalibrated clock issue, got %+v", a)
	}
	if !a.Tap.At.Equal(tap.At) {
		t.Fatal("raw device time must be retained")
	}
}

func TestAssignCorrectedTimeMovesRunBoundary(t *testing.T) {
	c := calibratedCatalog(t)

	// Raw 03:19:50 looks outside the run, but the slow clock corrects it to
	// 03:20:20, which is inside [03:20, 04:00].
	early := Assign(c, sampleTap("2026-01-15T03:19:50Z"))
	if early.Issue != "" || early.Position != 0 {
		t.Fatalf("corrected time should enter the run: %+v", early)
	}
	if want := eventTime("2026-01-15T03:20:20Z"); !early.OccurredAt.Equal(want) {
		t.Fatalf("occurred_at %s, want %s", early.OccurredAt, want)
	}
	if !early.Tap.At.Equal(eventTime("2026-01-15T03:19:50Z")) {
		t.Fatal("raw tap time must stay unchanged")
	}

	// Raw 03:59:40 corrects to 04:00:10 and falls outside the run.
	late := Assign(c, sampleTap("2026-01-15T03:59:40Z"))
	if late.Issue != "outside_run" {
		t.Fatalf("expected outside_run after correction, got %+v", late)
	}

	// Exactly on the run end remains inside.
	boundary := Assign(c, sampleTap("2026-01-15T03:59:30Z"))
	if boundary.Issue != "" || !boundary.OccurredAt.Equal(eventTime("2026-01-15T04:00:00Z")) {
		t.Fatalf("run end boundary: %+v", boundary)
	}
}

func TestAssignAliasResolutionUsesCorrectedTime(t *testing.T) {
	c := calibratedCatalog(t)
	// Raw 23:59:50 on Jan 15 precedes the alias change; corrected 00:00:20 on
	// Jan 16 crosses it, so the new alias must resolve.
	tap := sampleTap("2026-01-15T23:59:50Z")
	// The run starts later that day; use an all-day run for alias inspection.
	if err := c.PutRun(catalog.Run{
		ID: "R2", Route: "N7", Carrier: "alder", Vehicle: "N27",
		Start: eventTime("2026-01-15T00:00:00Z"), End: eventTime("2026-01-17T00:00:00Z"),
		Stops: []string{"north", "north-relocated"},
	}); err != nil {
		t.Fatal(err)
	}
	tap.RunID = "R2"
	a := Assign(c, tap)
	if a.Issue != "" || a.Stop != "north-relocated" || a.Position != 1 {
		t.Fatalf("alias should resolve at corrected time: %+v", a)
	}
}

func TestOrderedSortsByCorrectedOccurrence(t *testing.T) {
	c := calibratedCatalog(t)
	if err := c.PutCalibration(catalog.Calibration{
		Reader: "S42-front", Start: eventTime("2026-01-01T00:00:00Z"),
		End: eventTime("2026-02-01T00:00:00Z"), OffsetSeconds: -120,
	}); err != nil {
		t.Fatal(err)
	}
	if err := c.PutRun(catalog.Run{
		ID: "R9", Route: "S4", Carrier: "birch", Vehicle: "S42",
		Start: eventTime("2026-01-15T03:00:00Z"), End: eventTime("2026-01-15T05:00:00Z"),
		Stops: []string{"north", "junction"},
	}); err != nil {
		t.Fatal(err)
	}

	// Raw order is b(03:30) then a(03:31); corrected order flips because the
	// S42 clock is two minutes fast (corrected = raw - 120s).
	tapA := sampleTap("2026-01-15T03:31:00Z")
	tapA.ID = "a-n27"
	tapB := Tap{
		ID: "b-s42", Card: "c1", RunID: "R9", Vehicle: "S42",
		Reader: "S42-front", Code: "dock-n", At: eventTime("2026-01-15T03:30:00Z"),
		Kind: Board, Paid: 100,
	}
	rows := Ordered(c, map[string]Tap{"a-n27": tapA, "b-s42": tapB}, "c1")
	if len(rows) != 2 || rows[0].Tap.ID != "b-s42" || rows[1].Tap.ID != "a-n27" {
		t.Fatalf("expected corrected-time order b then a, got %+v", rows)
	}
	if want := eventTime("2026-01-15T03:28:00Z"); !rows[0].OccurredAt.Equal(want) {
		t.Fatalf("b corrected time %s, want %s", rows[0].OccurredAt, want)
	}
}

func TestAssignmentJSONOmitsZeroOccurrence(t *testing.T) {
	uncalibrated := Assign(catalog.New(), sampleTap("2026-01-15T03:30:00Z"))
	payload, err := json.Marshal(uncalibrated)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(payload), "occurred_at") {
		t.Fatalf("uncalibrated assignment must omit occurred_at: %s", payload)
	}
	var decoded Assignment
	if err := json.Unmarshal(payload, &decoded); err != nil {
		t.Fatal(err)
	}
	if !decoded.OccurredAt.IsZero() || decoded.Issue != "uncalibrated_clock" {
		t.Fatalf("round trip changed the assignment: %+v", decoded)
	}

	calibrated := Assign(calibratedCatalog(t), sampleTap("2026-01-15T03:30:00Z"))
	payload, err = json.Marshal(calibrated)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(payload), `"occurred_at":"2026-01-15T03:30:30Z"`) {
		t.Fatalf("calibrated assignment must carry the corrected time: %s", payload)
	}
}

func TestAddReplayConflictComparesRawTime(t *testing.T) {
	index := map[string]Tap{}
	tap := sampleTap("2026-01-15T03:30:00Z")
	added, err := Add(index, tap)
	if err != nil || !added {
		t.Fatalf("first add: added=%v err=%v", added, err)
	}
	// An identical retransmission normalizes to UTC and stays identical.
	added, err = Add(index, tap)
	if err != nil || added {
		t.Fatalf("replay: added=%v err=%v", added, err)
	}
	changed := tap
	changed.At = eventTime("2026-01-15T03:30:01Z")
	if _, err := Add(index, changed); err == nil {
		t.Fatal("changed raw evidence must conflict")
	}
}
