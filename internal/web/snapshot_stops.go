package web

import "github.com/asheshgoplani/agent-deck/internal/session"

// overlaySnapshot fills what a published snapshot cannot carry: the hook
// status, the recall annotations and the stored stop of each session.
func (s *Server) overlaySnapshot(snapshot *MenuSnapshot) {
	refreshSnapshotHookStatuses(snapshot, s.hookStatusLoader)
	applySnapshotAnnotations(snapshot, s.annotationLoader)
	applySnapshotStops(snapshot, s.stopLoader)
}

// applySnapshotStops sets MenuSession.Stop from the stop the notify daemon
// stored. The snapshot may come from a TUI's memory, so this runs per request
// and per SSE poll; an unchanged stop costs one stat per session.
func applySnapshotStops(snapshot *MenuSnapshot, load func(id string) *session.Stop) {
	if snapshot == nil || load == nil {
		return
	}
	for _, item := range snapshot.Items {
		if item.Type == MenuItemTypeSession && item.Session != nil {
			item.Session.Stop = load(item.Session.ID)
		}
	}
}
