package ledger

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"fareweave/internal/catalog"
	"fareweave/internal/clearing"
	"fareweave/internal/events"
)

func mustParse(value string) time.Time {
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		panic(err)
	}
	return parsed
}

// Ledgers written before drift calibration existed have no "calibrations"
// section. Restarting a process on such a file must still restore its records.
func TestOpenAcceptsLedgerWithoutCalibrations(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	legacy := State{
		Format:     formatVersion,
		FirstCycle: "2026-01",
		Revision:   1,
		Catalog: catalog.Catalog{
			Aliases: map[string][]catalog.Alias{},
			Runs:    map[string]catalog.Run{},
			// Calibrations deliberately left nil and absent from JSON.
		},
		Taps: map[string]events.Tap{
			"t1": {
				ID: "t1", Card: "c1", RunID: "R1", Vehicle: "N27",
				Reader: "N27-front", Code: "dock-n",
				At:   mustParse("2026-01-15T03:30:00Z"),
				Kind: events.Board, Paid: 100,
			},
		},
		Closed: []clearing.Snapshot{},
	}
	data, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}

	store, err := Open(path, "2026-01")
	if err != nil {
		t.Fatalf("open legacy ledger: %v", err)
	}
	state, err := store.Read()
	if err != nil {
		t.Fatal(err)
	}
	if state.Catalog.Calibrations == nil {
		t.Fatal("missing calibration section should be initialized to an empty map")
	}
	if _, ok := state.Catalog.Occurrence("N27-front", mustParse("2026-01-15T03:30:00Z")); ok {
		t.Fatal("legacy reader must remain uncalibrated until a correction is published")
	}
	if err := state.Catalog.PutCalibration(catalog.Calibration{
		Reader: "N27-front",
		Start:  mustParse("2026-01-01T00:00:00Z"),
		End:    mustParse("2026-02-01T00:00:00Z"),
	}); err != nil {
		t.Fatalf("publish after legacy load: %v", err)
	}
}
