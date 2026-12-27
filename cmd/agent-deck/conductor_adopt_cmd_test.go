package main

import (
	"strings"
	"testing"
	"time"

	"github.com/asheshgoplani/agent-deck/internal/session"
)

func TestAdoptConductorSession(t *testing.T) {
	bare := func(id, title string) *session.Instance { return &session.Instance{ID: id, Title: title} }
	tests := []struct {
		name      string
		instances []*session.Instance
		wantID    string
		wantErr   string
	}{
		{name: "bare title", instances: []*session.Instance{bare("a", "piper"), bare("b", "worker")}, wantID: "a"},
		{name: "prefixed title is renamed", instances: []*session.Instance{bare("a", "conductor-piper")}, wantID: "a"},
		{name: "already adopted", instances: []*session.Instance{{ID: "a", Title: "piper", IsConductor: true, ConductorName: "piper"}}, wantID: "a"},
		{name: "archived is ignored", instances: []*session.Instance{{ID: "a", Title: "piper", ArchivedAt: time.Now()}}, wantErr: "no session"},
		{name: "no session", instances: []*session.Instance{bare("b", "worker")}, wantErr: "no session"},
		{name: "two candidates", instances: []*session.Instance{bare("a", "piper"), bare("b", "conductor-piper")}, wantErr: "a, b"},
		{name: "other conductor keeps its identity", instances: []*session.Instance{{ID: "a", Title: "piper", IsConductor: true, ConductorName: "ops"}}, wantErr: "already holds the title"},
		{name: "another conductor under a prefixed title is left alone", instances: []*session.Instance{{ID: "a", Title: "conductor-piper", IsConductor: true, ConductorName: "ops"}}, wantErr: "no session"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before := len(tt.instances)
			got, err := adoptConductorSession(tt.instances, "piper")
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want it to contain %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.ID != tt.wantID || got.Title != "piper" || !got.IsConductor || got.ConductorName != "piper" {
				t.Fatalf("adopted %s title=%q is_conductor=%v name=%q", got.ID, got.Title, got.IsConductor, got.ConductorName)
			}
			if len(tt.instances) != before || session.FindConductorInstance(tt.instances, "piper") != got {
				t.Fatal("adopted session is not the one conductor lookup finds")
			}
		})
	}
}
