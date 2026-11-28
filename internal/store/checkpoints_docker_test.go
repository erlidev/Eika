//go:build docker

package store_test

import (
	"testing"
	"time"

	"github.com/erlidev/eika/internal/store"
	"github.com/erlidev/eika/internal/store/storetest"
)

func TestPruneCheckpointsDropsOnlyTheOldOnesAndNamesTheirComputers(t *testing.T) {
	ctx := t.Context()
	st := storetest.Open(t)
	now := time.Now()
	for _, c := range []store.Checkpoint{
		{RunID: "old", ComputerID: "cx1", Dir: "app", Label: "start", Commit: "a", At: now.Add(-31 * 24 * time.Hour)},
		{RunID: "old2", ComputerID: "cx1", Dir: "app", Label: "restore", Commit: "b", At: now.Add(-32 * 24 * time.Hour)},
		{RunID: "new", ComputerID: "cx2", Dir: "app", Label: "end", Commit: "c", At: now.Add(-29 * 24 * time.Hour)},
	} {
		if err := st.AddCheckpoint(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	computers, err := st.PruneCheckpoints(ctx, now.Add(-30*24*time.Hour))
	if err != nil || len(computers) != 1 || computers[0] != "cx1" {
		t.Fatalf("PruneCheckpoints = %v, %v; want cx1 once", computers, err)
	}
	if rows, err := st.RunCheckpoints(ctx, "new"); err != nil || len(rows) != 1 {
		t.Errorf("recent checkpoint = %v, %v; want kept", rows, err)
	}
	if rows, err := st.RunCheckpoints(ctx, "old"); err != nil || len(rows) != 0 {
		t.Errorf("old checkpoint = %v, %v; want gone", rows, err)
	}
}
