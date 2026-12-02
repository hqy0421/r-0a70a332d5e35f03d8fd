package journey

import (
	"testing"
	"time"

	"fareweave/internal/events"
)

func jt(value string) time.Time {
	t, err := time.Parse(time.RFC3339, value)
	if err != nil {
		panic(err)
	}
	return t
}

func assignment(id string, kind events.Kind, raw, occurred string, position int, paid int64) events.Assignment {
	return events.Assignment{
		Tap: events.Tap{
			ID: id, Card: "c1", RunID: "R1", Vehicle: "N27",
			Reader: "N27-front", Code: "dock-x", At: jt(raw), Kind: kind, Paid: paid,
		},
		OccurredAt: jt(occurred),
		Stop:       "junction", Position: position,
		ServiceDay: "2026-01-15", Route: "N7", Carrier: "alder",
	}
}

func TestBuildAlightOrderUsesCorrectedTime(t *testing.T) {
	// Raw alight (03:30:30) follows raw board (03:30:00), but the board's
	// +60s drift corrects it to 03:31:00, later than the uncorrected alight.
	board := assignment("board", events.Board, "2026-01-15T03:30:00Z", "2026-01-15T03:31:00Z", 0, 100)
	alight := assignment("alight", events.Alight, "2026-01-15T03:30:30Z", "2026-01-15T03:30:30Z", 1, 0)
	result := Build([]events.Assignment{board, alight})
	if len(result.Journeys) != 1 {
		t.Fatalf("expected one journey, got %+v", result)
	}
	if got := findIssue(result, "alight"); got != "invalid_alight_order" {
		t.Fatalf("alight issue = %q, want invalid_alight_order", got)
	}
	if result.Journeys[0].Legs[0].Alight != nil {
		t.Fatal("invalid alight must not be attached to the leg")
	}

	// With the same drift applied to the alight, corrected order is valid.
	alight.OccurredAt = jt("2026-01-15T03:31:30Z")
	result = Build([]events.Assignment{board, alight})
	if len(result.Issues) != 0 || result.Journeys[0].Legs[0].Alight == nil {
		t.Fatalf("corrected alight should attach: %+v", result)
	}
	if !result.Journeys[0].FirstAt.Equal(board.OccurredAt) {
		t.Fatal("journey first_at must be the corrected boarding time")
	}
}

func TestBuildTransferWindowUsesCorrectedTime(t *testing.T) {
	first := assignment("paid-board", events.Board, "2026-01-15T03:00:00Z", "2026-01-15T03:00:00Z", 0, 100)
	first.Stop, first.Position = "north", 0
	firstAlight := assignment("paid-alight", events.Alight, "2026-01-15T03:20:00Z", "2026-01-15T03:20:00Z", 1, 0)
	transfer := assignment("transfer-board", events.Board, "2026-01-15T04:29:00Z",
		"2026-01-15T04:30:00Z", 0, 0)
	// A transfer can only start at the station where the previous leg ended.
	transfer.Stop = "junction"
	transferAlight := assignment("transfer-alight", events.Alight, "2026-01-15T04:40:00Z",
		"2026-01-15T04:40:00Z", 1, 0)
	transferAlight.Stop = "south"

	// Exactly 90 corrected minutes after the first boarding is still inside
	// the transfer window, even though the raw gap is 89 minutes.
	result := Build([]events.Assignment{first, firstAlight, transfer, transferAlight})
	if len(result.Issues) != 0 {
		t.Fatalf("boundary transfer should join the journey cleanly: %+v", result)
	}
	if len(result.Journeys) != 1 || len(result.Journeys[0].Legs) != 2 {
		t.Fatalf("expected one journey with two legs: %+v", result)
	}

	// One corrected second beyond the window rejects the transfer regardless
	// of the raw timestamps; its orphaned alight then reports a missing board.
	transfer.OccurredAt = jt("2026-01-15T04:30:01Z")
	result = Build([]events.Assignment{first, firstAlight, transfer, transferAlight})
	if got := findIssue(result, "transfer-board"); got != "unqualified_transfer" {
		t.Fatalf("late transfer issue = %q, want unqualified_transfer", got)
	}
}

func TestBuildUncalibratedEvidenceStaysOut(t *testing.T) {
	board := assignment("board", events.Board, "2026-01-15T03:00:00Z", "2026-01-15T03:00:00Z", 0, 100)
	unknown := events.Assignment{
		Tap:        events.Tap{ID: "rogue", Card: "c1", At: jt("2026-01-15T03:10:00Z"), Kind: events.Board},
		OccurredAt: time.Time{}, Issue: "uncalibrated_clock", Position: -1,
	}
	result := Build([]events.Assignment{board, unknown})
	if len(result.Journeys) != 1 {
		t.Fatalf("uncalibrated tap must not open a journey: %+v", result)
	}
	if got := findIssue(result, "rogue"); got != "uncalibrated_clock" {
		t.Fatalf("rogue issue = %q, want uncalibrated_clock", got)
	}
}

func findIssue(r Result, tapID string) string {
	for _, issue := range r.Issues {
		if issue.TapID == tapID {
			return issue.Code
		}
	}
	return ""
}
