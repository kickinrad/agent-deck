package costs

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// Store persists and queries cost events in SQLite.
type Store struct {
	db  *sql.DB
	now func() time.Time
}

// NewStore creates a Store using an existing database connection.
func NewStore(db *sql.DB) *Store {
	return &Store{db: db, now: time.Now}
}

// SetClock overrides the clock used for time-windowed queries. Tests use this
// to pin "now" to a deterministic instant (e.g. a Monday UTC boundary).
func (s *Store) SetClock(now func() time.Time) {
	s.now = now
}

// DB returns the underlying database for transactional operations.
func (s *Store) DB() *sql.DB {
	return s.db
}

// WriteCostEvent inserts a cost event.
func (s *Store) WriteCostEvent(ev CostEvent) error {
	_, err := s.db.Exec(`
		INSERT INTO cost_events (id, session_id, timestamp, model, input_tokens, output_tokens,
			cache_read_tokens, cache_write_tokens, cost_microdollars)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ev.ID, ev.SessionID, ev.Timestamp.UTC().Format(time.RFC3339), ev.Model,
		ev.InputTokens, ev.OutputTokens, ev.CacheReadTokens, ev.CacheWriteTokens,
		ev.CostMicrodollars,
	)
	return err
}

// WriteCostEventTx inserts a cost event within a transaction.
func (s *Store) WriteCostEventTx(tx *sql.Tx, ev CostEvent) error {
	_, err := tx.Exec(`
		INSERT INTO cost_events (id, session_id, timestamp, model, input_tokens, output_tokens,
			cache_read_tokens, cache_write_tokens, cost_microdollars)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ev.ID, ev.SessionID, ev.Timestamp.UTC().Format(time.RFC3339), ev.Model,
		ev.InputTokens, ev.OutputTokens, ev.CacheReadTokens, ev.CacheWriteTokens,
		ev.CostMicrodollars,
	)
	return err
}

// TotalBySession returns aggregated costs for a session.
func (s *Store) TotalBySession(sessionID string) (CostSummary, error) {
	return s.querySum(`WHERE session_id = ?`, sessionID)
}

// TotalToday returns today's total costs.
func (s *Store) TotalToday() (CostSummary, error) {
	where, _ := costPeriodWhere("today")
	return s.querySum(string(where))
}

// TotalThisWeek returns this week's total costs (Monday start), computed from
// the injected clock like TotalLastWeek so the two windows meet at Monday.
func (s *Store) TotalThisWeek() (CostSummary, error) {
	return s.querySum(`WHERE timestamp >= ?`, s.thisMonday().Format(time.RFC3339))
}

// TotalThisMonth returns this month's total costs.
func (s *Store) TotalThisMonth() (CostSummary, error) {
	where, _ := costPeriodWhere("month")
	return s.querySum(string(where))
}

// TotalYesterday returns the prior day's total costs (00:00:00 UTC of
// yesterday inclusive to 00:00:00 UTC of today exclusive).
func (s *Store) TotalYesterday() (CostSummary, error) {
	return s.querySum(`WHERE timestamp >= date('now', 'start of day', '-1 day')
		AND timestamp < date('now', 'start of day')`)
}

// TotalLastWeek returns the prior ISO-week's total costs (Monday start).
// Boundaries are computed in Go from the injected clock so the result is
// stable across the Monday UTC tick — SQLite's `date('now', 'weekday 1')`
// is a no-op on Monday and shifts the window by 7 days, producing the
// week-before-last instead of last week (#932).
func (s *Store) TotalLastWeek() (CostSummary, error) {
	thisMonday := s.thisMonday()
	lastMonday := thisMonday.AddDate(0, 0, -7)
	return s.querySum(`WHERE timestamp >= ? AND timestamp < ?`,
		lastMonday.Format(time.RFC3339), thisMonday.Format(time.RFC3339))
}

// thisMonday returns 00:00 UTC of the current ISO week's Monday.
func (s *Store) thisMonday() time.Time {
	now := s.now().UTC()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	daysSinceMonday := (int(today.Weekday()) + 6) % 7 // Mon=0..Sun=6
	return today.AddDate(0, 0, -daysSinceMonday)
}

// TotalLastMonth returns the prior calendar month's total costs.
func (s *Store) TotalLastMonth() (CostSummary, error) {
	return s.querySum(`WHERE timestamp >= date('now', 'start of month', '-1 month')
		AND timestamp < date('now', 'start of month')`)
}

// TopSessionsByCost returns the top N sessions by total cost.
// Joins with instances table to get session titles and groups.
func (s *Store) TopSessionsByCost(limit int) ([]SessionCost, error) {
	return s.topSessionsByCost(limit, "")
}

func (s *Store) topSessionsByCost(limit int, where periodClause) ([]SessionCost, error) {
	//nolint:gosec // G202: where is a periodClause, empty or a constant fragment from costPeriodWhere; limit is bound via ?
	rows, err := s.db.Query(`
		SELECT ce.session_id, COALESCE(i.title, ce.session_id), COALESCE(i.group_path, ''),
			SUM(ce.cost_microdollars), COUNT(*)
		FROM cost_events ce
		LEFT JOIN instances i ON ce.session_id = i.id
		`+string(where)+`
		GROUP BY ce.session_id
		ORDER BY SUM(ce.cost_microdollars) DESC
		LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var result []SessionCost
	for rows.Next() {
		var sc SessionCost
		if err := rows.Scan(&sc.SessionID, &sc.SessionTitle, &sc.Group, &sc.CostMicrodollars, &sc.EventCount); err != nil {
			return nil, err
		}
		result = append(result, sc)
	}
	return result, rows.Err()
}

// CostByModel returns total cost per model.
func (s *Store) CostByModel() (map[string]int64, error) {
	return s.costByModel("")
}

func (s *Store) costByModel(where periodClause) (map[string]int64, error) {
	//nolint:gosec // G202: where is a periodClause, empty or a constant fragment from costPeriodWhere
	rows, err := s.db.Query(`
		SELECT model, SUM(cost_microdollars)
		FROM cost_events ` + string(where) + `
		GROUP BY model`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	result := make(map[string]int64)
	for rows.Next() {
		var model string
		var cost int64
		if err := rows.Scan(&model, &cost); err != nil {
			return nil, err
		}
		result[model] = cost
	}
	return result, rows.Err()
}

// TotalByDateRange returns daily costs within a date range.
func (s *Store) TotalByDateRange(from, to time.Time) ([]DailyCost, error) {
	rows, err := s.db.Query(`
		SELECT date(timestamp), SUM(cost_microdollars)
		FROM cost_events
		WHERE timestamp >= ? AND timestamp < ?
		GROUP BY date(timestamp)
		ORDER BY date(timestamp)`,
		from.UTC().Format(time.RFC3339), to.UTC().Format(time.RFC3339))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var result []DailyCost
	for rows.Next() {
		var dateStr string
		var dc DailyCost
		if err := rows.Scan(&dateStr, &dc.CostMicrodollars); err != nil {
			return nil, err
		}
		dc.Date, _ = time.Parse("2006-01-02", dateStr)
		result = append(result, dc)
	}
	return result, rows.Err()
}

// ProjectedMonthly estimates monthly spend based on rolling 7-day average.
// Stored timestamps are RFC3339; normalize before comparing with SQLite datetime.
func (s *Store) ProjectedMonthly() (int64, error) {
	var total sql.NullInt64
	err := s.db.QueryRow(`
		SELECT SUM(cost_microdollars)
		FROM cost_events
		WHERE datetime(timestamp) >= datetime('now', '-7 days')`).Scan(&total)
	if err != nil {
		return 0, err
	}
	if !total.Valid {
		return 0, nil
	}
	dailyAvg := total.Int64 / 7
	return dailyAvg * 30, nil
}

// PurgeOlderThan deletes events older than the given number of days. Returns count deleted.
// Stored timestamps are RFC3339; normalize before comparing with SQLite datetime.
func (s *Store) PurgeOlderThan(days int) (int64, error) {
	result, err := s.db.Exec(`
		DELETE FROM cost_events
		WHERE datetime(timestamp) < datetime('now', ? || ' days')`,
		fmt.Sprintf("-%d", days))
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// RunningTotal returns the sum of costs for a session within a time window (for use in a transaction).
func (s *Store) RunningTotal(tx *sql.Tx, sessionID string, since time.Time) (int64, error) {
	var total sql.NullInt64
	err := tx.QueryRow(`
		SELECT SUM(cost_microdollars) FROM cost_events
		WHERE session_id = ? AND timestamp >= ?`,
		sessionID, since.UTC().Format(time.RFC3339)).Scan(&total)
	if err != nil {
		return 0, err
	}
	if !total.Valid {
		return 0, nil
	}
	return total.Int64, nil
}

// GlobalRunningTotal returns the sum of all costs within a time window (for use in a transaction).
func (s *Store) GlobalRunningTotal(tx *sql.Tx, since time.Time) (int64, error) {
	var total sql.NullInt64
	err := tx.QueryRow(`
		SELECT SUM(cost_microdollars) FROM cost_events
		WHERE timestamp >= ?`, since.UTC().Format(time.RFC3339)).Scan(&total)
	if err != nil {
		return 0, err
	}
	if !total.Valid {
		return 0, nil
	}
	return total.Int64, nil
}

// GroupRunningTotal returns the sum of costs for a set of sessions within a time window.
func (s *Store) GroupRunningTotal(tx *sql.Tx, sessionIDs []string, since time.Time) (int64, error) {
	if len(sessionIDs) == 0 {
		return 0, nil
	}
	placeholders := "?" + repeatArg(len(sessionIDs)-1)
	// #nosec G201 -- placeholders is "?, ?, ?" generated by repeatArg; all
	// values flow through args[], never interpolated into the SQL string.
	query := fmt.Sprintf(`SELECT COALESCE(SUM(cost_microdollars), 0) FROM cost_events WHERE session_id IN (%s) AND timestamp >= ?`, placeholders)
	args := make([]any, len(sessionIDs)+1)
	for i, id := range sessionIDs {
		args[i] = id
	}
	args[len(sessionIDs)] = since.UTC().Format(time.RFC3339)
	var total int64
	err := tx.QueryRow(query, args...).Scan(&total)
	return total, err
}

func (s *Store) querySum(where string, args ...any) (CostSummary, error) {
	var cs CostSummary
	err := s.db.QueryRow(`
		SELECT COALESCE(SUM(cost_microdollars), 0),
			COALESCE(SUM(input_tokens), 0),
			COALESCE(SUM(output_tokens), 0),
			COALESCE(SUM(cache_read_tokens), 0),
			COALESCE(SUM(cache_write_tokens), 0),
			COUNT(*)
		FROM cost_events `+where, args...).Scan(
		&cs.TotalCostMicrodollars,
		&cs.TotalInputTokens,
		&cs.TotalOutputTokens,
		&cs.TotalCacheReadTokens,
		&cs.TotalCacheWriteTokens,
		&cs.EventCount,
	)
	return cs, err
}

// DailyBySession returns daily costs for a specific session.
func (s *Store) DailyBySession(sessionID string, from, to time.Time) ([]DailyCost, error) {
	rows, err := s.db.Query(`
		SELECT date(timestamp), SUM(cost_microdollars)
		FROM cost_events
		WHERE session_id = ? AND timestamp >= ? AND timestamp < ?
		GROUP BY date(timestamp)
		ORDER BY date(timestamp)`,
		sessionID, from.UTC().Format(time.RFC3339), to.UTC().Format(time.RFC3339))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var result []DailyCost
	for rows.Next() {
		var dateStr string
		var dc DailyCost
		if err := rows.Scan(&dateStr, &dc.CostMicrodollars); err != nil {
			return nil, err
		}
		dc.Date, _ = time.Parse("2006-01-02", dateStr)
		result = append(result, dc)
	}
	return result, rows.Err()
}

// CostByModelForSession returns cost per model for a specific session.
func (s *Store) CostByModelForSession(sessionID string) (map[string]int64, error) {
	rows, err := s.db.Query(`
		SELECT model, SUM(cost_microdollars)
		FROM cost_events
		WHERE session_id = ?
		GROUP BY model`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	result := make(map[string]int64)
	for rows.Next() {
		var model string
		var cost int64
		if err := rows.Scan(&model, &cost); err != nil {
			return nil, err
		}
		result[model] = cost
	}
	return result, rows.Err()
}

func repeatArg(n int) string {
	s := ""
	for i := 0; i < n; i++ {
		s += ", ?"
	}
	return s
}

// PageEventsAfter returns up to `limit` cost_events with rowid > afterRowID,
// ordered by rowid ascending, plus the rowid of the last returned row (or
// afterRowID itself if no rows were returned). Use 0 as the initial
// afterRowID. Cursor-based pagination is stable under concurrent inserts.
func (s *Store) PageEventsAfter(afterRowID int64, limit int) ([]CostEvent, int64, error) {
	rows, err := s.db.Query(`
		SELECT rowid, id, session_id, timestamp, model,
			input_tokens, output_tokens, cache_read_tokens, cache_write_tokens,
			cost_microdollars
		FROM cost_events
		WHERE rowid > ?
		ORDER BY rowid ASC
		LIMIT ?`, afterRowID, limit)
	if err != nil {
		return nil, afterRowID, err
	}
	defer rows.Close()

	lastRowID := afterRowID
	var result []CostEvent
	for rows.Next() {
		var (
			rowid int64
			ev    CostEvent
			ts    string
		)
		if err := rows.Scan(
			&rowid, &ev.ID, &ev.SessionID, &ts, &ev.Model,
			&ev.InputTokens, &ev.OutputTokens, &ev.CacheReadTokens, &ev.CacheWriteTokens,
			&ev.CostMicrodollars,
		); err != nil {
			return nil, afterRowID, err
		}
		ev.Timestamp, _ = time.Parse(time.RFC3339, ts)
		lastRowID = rowid
		result = append(result, ev)
	}
	return result, lastRowID, rows.Err()
}

// ApplyCostUpdates writes a batch of cost_microdollars updates within a single
// transaction. The map key is cost_event id. Returns an error and rolls back
// on any failure; on success commits and returns nil.
func (s *Store) ApplyCostUpdates(ctx context.Context, updates map[string]int64) error {
	if len(updates) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	stmt, err := tx.PrepareContext(ctx, `UPDATE cost_events SET cost_microdollars = ? WHERE id = ?`)
	if err != nil {
		return fmt.Errorf("prepare update: %w", err)
	}
	defer stmt.Close()

	for id, value := range updates {
		if _, err := stmt.ExecContext(ctx, value, id); err != nil {
			return fmt.Errorf("update %s: %w", id, err)
		}
	}
	return tx.Commit()
}

// RepriceZeroCost prices the cost_events stored at $0 with tokens whose
// model pricer now knows (rows recorded before their model was in the
// pricing table), and returns how many rows it updated. Rows that already
// carry a cost are left as recorded; Recompute reprices those.
func (s *Store) RepriceZeroCost(ctx context.Context, pricer *Pricer) (int, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, model, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens
		FROM cost_events
		WHERE cost_microdollars = 0
			AND input_tokens + output_tokens + cache_read_tokens + cache_write_tokens > 0`)
	if err != nil {
		return 0, fmt.Errorf("query zero-cost events: %w", err)
	}
	updates := map[string]int64{}
	for rows.Next() {
		var ev CostEvent
		if err := rows.Scan(&ev.ID, &ev.Model, &ev.InputTokens, &ev.OutputTokens, &ev.CacheReadTokens, &ev.CacheWriteTokens); err != nil {
			rows.Close()
			return 0, fmt.Errorf("scan zero-cost event: %w", err)
		}
		if cost := pricer.ComputeCost(ev.Model, ev.InputTokens, ev.OutputTokens, ev.CacheReadTokens, ev.CacheWriteTokens); cost > 0 {
			updates[ev.ID] = cost
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("read zero-cost events: %w", err)
	}
	if err := s.ApplyCostUpdates(ctx, updates); err != nil {
		return 0, fmt.Errorf("apply repriced costs: %w", err)
	}
	return len(updates), nil
}

// BatchSessionMetrics returns aggregated cost, token, and timestamp span metrics
// for the given session IDs in a single SQL query. IDs are trimmed and deduplicated;
// sessions with no cost events are omitted from the returned map.
func (s *Store) BatchSessionMetrics(ids []string) (map[string]SessionMetrics, error) {
	result := make(map[string]SessionMetrics)
	seen := make(map[string]struct{}, len(ids))
	unique := make([]string, 0, len(ids))
	for _, raw := range ids {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		unique = append(unique, id)
	}
	if len(unique) == 0 {
		return result, nil
	}

	placeholders := "?" + repeatArg(len(unique)-1)
	// #nosec G201 -- placeholders is "?, ?, ?" generated by repeatArg; all
	// values flow through args[], never interpolated into the SQL string.
	query := fmt.Sprintf(`
		SELECT session_id,
			COALESCE(SUM(cost_microdollars), 0),
			COALESCE(SUM(input_tokens), 0),
			COALESCE(SUM(output_tokens), 0),
			COALESCE(SUM(cache_read_tokens), 0),
			COALESCE(SUM(cache_write_tokens), 0),
			COUNT(*),
			COALESCE(MIN(timestamp), ''),
			COALESCE(MAX(timestamp), '')
		FROM cost_events
		WHERE session_id IN (%s)
		GROUP BY session_id`, placeholders)

	args := make([]any, len(unique))
	for i, id := range unique {
		args[i] = id
	}

	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("query batch session metrics: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var (
			m       SessionMetrics
			firstTS string
			lastTS  string
		)
		if err := rows.Scan(
			&m.SessionID,
			&m.CostMicrodollars,
			&m.InputTokens,
			&m.OutputTokens,
			&m.CacheReadTokens,
			&m.CacheWriteTokens,
			&m.EventCount,
			&firstTS,
			&lastTS,
		); err != nil {
			return nil, fmt.Errorf("scan batch session metrics: %w", err)
		}
		m.FirstEventAt = parseCostTimestamp(firstTS)
		m.LastEventAt = parseCostTimestamp(lastTS)
		result[m.SessionID] = m
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate batch session metrics: %w", err)
	}
	return result, nil
}

// SessionMetrics returns aggregated metrics and per-model costs for a single session.
func (s *Store) SessionMetrics(sessionID string) (SessionMetrics, error) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return SessionMetrics{}, nil
	}
	batch, err := s.BatchSessionMetrics([]string{sessionID})
	if err != nil {
		return SessionMetrics{}, err
	}
	models, err := s.CostByModelForSession(sessionID)
	if err != nil {
		return SessionMetrics{}, fmt.Errorf("query models for session %q: %w", sessionID, err)
	}
	m := batch[sessionID]
	m.SessionID = sessionID
	m.Models = models
	return m, nil
}

// SessionSubtreeRollup returns the total cost in microdollars and count of all
// descendant sessions under rootID, traversing parent_session_id links with
// cycle protection.
func (s *Store) SessionSubtreeRollup(rootID string) (childrenCostMicro int64, childrenCount int, err error) {
	rootID = strings.TrimSpace(rootID)
	if rootID == "" {
		return 0, 0, nil
	}

	rows, err := s.db.Query(`SELECT id, parent_session_id FROM instances WHERE parent_session_id != ''`)
	if err != nil {
		return 0, 0, fmt.Errorf("query instance parent links: %w", err)
	}
	defer rows.Close()

	children := make(map[string][]string)
	for rows.Next() {
		var id, parentID string
		if err := rows.Scan(&id, &parentID); err != nil {
			return 0, 0, fmt.Errorf("scan instance parent link: %w", err)
		}
		children[parentID] = append(children[parentID], id)
	}
	if err := rows.Err(); err != nil {
		return 0, 0, fmt.Errorf("iterate instance parent links: %w", err)
	}

	visited := map[string]bool{rootID: true}
	queue := []string{rootID}
	var descendants []string
	for len(queue) > 0 {
		curr := queue[0]
		queue = queue[1:]
		for _, child := range children[curr] {
			if visited[child] {
				continue
			}
			visited[child] = true
			descendants = append(descendants, child)
			queue = append(queue, child)
		}
	}

	if len(descendants) == 0 {
		return 0, 0, nil
	}

	placeholders := "?" + repeatArg(len(descendants)-1)
	// #nosec G201 -- placeholders is "?, ?, ?" generated by repeatArg; all
	// values flow through args[], never interpolated into the SQL string.
	query := fmt.Sprintf(`SELECT COALESCE(SUM(cost_microdollars), 0) FROM cost_events WHERE session_id IN (%s)`, placeholders)
	args := make([]any, len(descendants))
	for i, id := range descendants {
		args[i] = id
	}

	var sum int64
	if err := s.db.QueryRow(query, args...).Scan(&sum); err != nil {
		return 0, 0, fmt.Errorf("query subtree cost rollup: %w", err)
	}
	return sum, len(descendants), nil
}

func parseCostTimestamp(ts string) time.Time {
	if ts == "" {
		return time.Time{}
	}
	if parsed, err := time.Parse(time.RFC3339, ts); err == nil {
		return parsed
	}
	if parsed, err := time.Parse("2006-01-02 15:04:05", ts); err == nil {
		return parsed.UTC()
	}
	return time.Time{}
}
