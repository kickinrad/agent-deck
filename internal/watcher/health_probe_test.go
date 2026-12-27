package watcher

import (
	"testing"
	"time"
)

func TestRecordProbe_PersistsIdleHealthAndKeepsCursor(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	const name = "idle"
	if err := SaveState(name, &WatcherState{DedupCursor: "m1", AdapterHealthy: true}); err != nil {
		t.Fatal(err)
	}
	e := &Engine{}
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	failing := NewHealthTracker(name, 60)
	failing.SetAdapterHealth(false)
	failing.RecordError()
	failing.RecordError()
	for i := range healthWindowCap + 1 {
		e.recordProbe(name, failing, at.Add(time.Duration(i)*time.Second))
	}
	st, err := LoadState(name)
	if err != nil {
		t.Fatal(err)
	}
	if st.AdapterHealthy || st.ErrorCount != 2 || st.DedupCursor != "m1" || !st.LastEventTS.IsZero() {
		t.Fatalf("state = %+v", st)
	}
	if len(st.HealthWindow) != healthWindowCap || !st.LastProbe().Equal(at.Add(healthWindowCap*time.Second)) {
		t.Fatalf("window len=%d last=%v", len(st.HealthWindow), st.LastProbe())
	}
}
