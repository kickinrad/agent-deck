package web

import (
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/asheshgoplani/agent-deck/internal/costs"
	"github.com/asheshgoplani/agent-deck/internal/logging"
	"github.com/asheshgoplani/agent-deck/internal/recall"
	"github.com/asheshgoplani/agent-deck/internal/session"
)

type batchSessionMetric struct {
	CostUSD      float64 `json:"cost_usd"`
	Tokens       int64   `json:"tokens"`
	CacheHitRate float64 `json:"cache_hit_rate"`
	Events       int     `json:"events"`
}

type sessionActivity struct {
	Turns      int `json:"turns"`
	ToolCalls  int `json:"tool_calls"`
	Errors     int `json:"errors"`
	Interrupts int `json:"interrupts"`
	Compacts   int `json:"compacts"`
}

func defaultLoadSessionActivity(sessionID string) *sessionActivity {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil
	}
	if cfg, _ := session.LoadUserConfig(); cfg == nil || !cfg.Recall.GetEnabled() {
		return nil
	}
	dbPath, err := recall.DBPath()
	if err != nil {
		return nil
	}
	if _, err := os.Stat(dbPath); err != nil {
		return nil
	}
	db, err := sql.Open("sqlite", "file:"+dbPath+"?mode=ro&_pragma=busy_timeout(2000)&_pragma=query_only(1)")
	if err != nil {
		return nil
	}
	defer func() { _ = db.Close() }()

	var (
		act   sessionActivity
		count int
	)
	err = db.QueryRow(`
		SELECT COALESCE(SUM(turns), 0),
			COALESCE(SUM(tool_calls), 0),
			COALESCE(SUM(errors), 0),
			COALESCE(SUM(interrupts), 0),
			COALESCE(SUM(compacts), 0),
			COUNT(*)
		FROM session
		WHERE deck_id = ?`, sessionID).Scan(
		&act.Turns,
		&act.ToolCalls,
		&act.Errors,
		&act.Interrupts,
		&act.Compacts,
		&count,
	)
	if err != nil || count == 0 {
		return nil
	}
	return &act
}

func (s *Server) handleCostsSummary(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeAPIError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
		return
	}
	if !s.authorizeRequest(r) {
		writeAPIError(w, http.StatusUnauthorized, "UNAUTHORIZED", "unauthorized")
		return
	}
	if s.costStore == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "UNAVAILABLE", "cost tracking not enabled")
		return
	}

	today, err := s.costStore.TotalToday()
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to query today costs")
		return
	}
	week, err := s.costStore.TotalThisWeek()
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to query week costs")
		return
	}
	month, err := s.costStore.TotalThisMonth()
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to query month costs")
		return
	}
	projected, err := s.costStore.ProjectedMonthly()
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to calculate projection")
		return
	}

	todayTokens := today.TotalInputTokens + today.TotalOutputTokens + today.TotalCacheReadTokens + today.TotalCacheWriteTokens
	todayCacheHitRate := costs.CacheHitRate(today.TotalInputTokens, today.TotalCacheReadTokens, today.TotalCacheWriteTokens)

	writeJSON(w, http.StatusOK, map[string]any{
		"today_usd":            microToUSD(today.TotalCostMicrodollars),
		"week_usd":             microToUSD(week.TotalCostMicrodollars),
		"month_usd":            microToUSD(month.TotalCostMicrodollars),
		"projected_usd":        microToUSD(projected),
		"today_events":         today.EventCount,
		"week_events":          week.EventCount,
		"month_events":         month.EventCount,
		"today_tokens":         todayTokens,
		"today_cache_hit_rate": todayCacheHitRate,
	})
}

func (s *Server) handleCostsDaily(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeAPIError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
		return
	}
	if !s.authorizeRequest(r) {
		writeAPIError(w, http.StatusUnauthorized, "UNAUTHORIZED", "unauthorized")
		return
	}
	if s.costStore == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "UNAVAILABLE", "cost tracking not enabled")
		return
	}

	days := 30
	if d := r.URL.Query().Get("days"); d != "" {
		if v, err := strconv.Atoi(d); err == nil && v > 0 && v <= 365 {
			days = v
		}
	}

	result, err := s.costStore.DashboardDaily(days)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to query daily costs")
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleCostsSessions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeAPIError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
		return
	}
	if !s.authorizeRequest(r) {
		writeAPIError(w, http.StatusUnauthorized, "UNAUTHORIZED", "unauthorized")
		return
	}
	if s.costStore == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "UNAVAILABLE", "cost tracking not enabled")
		return
	}

	limit := 100
	if value := r.URL.Query().Get("limit"); value != "" {
		parsed, err := strconv.Atoi(value)
		if err != nil || parsed < 1 || parsed > 500 {
			writeAPIError(w, http.StatusBadRequest, "INVALID_REQUEST", "limit must be between 1 and 500")
			return
		}
		limit = parsed
	}
	period, err := dashboardCostPeriod(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "INVALID_REQUEST", err.Error())
		return
	}
	result, err := s.costStore.DashboardSessions(limit, period)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to query session costs")
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleCostsModels(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeAPIError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
		return
	}
	if !s.authorizeRequest(r) {
		writeAPIError(w, http.StatusUnauthorized, "UNAUTHORIZED", "unauthorized")
		return
	}
	if s.costStore == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "UNAVAILABLE", "cost tracking not enabled")
		return
	}

	period, err := dashboardCostPeriod(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "INVALID_REQUEST", err.Error())
		return
	}
	result, err := s.costStore.DashboardModels(period)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to query model costs")
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleCostsExport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeAPIError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
		return
	}
	if !s.authorizeRequest(r) {
		writeAPIError(w, http.StatusUnauthorized, "UNAUTHORIZED", "unauthorized")
		return
	}
	if s.costStore == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "UNAVAILABLE", "cost tracking not enabled")
		return
	}

	format := r.URL.Query().Get("format")
	if format == "" {
		format = "json"
	}
	if format != "csv" && format != "json" {
		writeAPIError(w, http.StatusBadRequest, "INVALID_REQUEST", "format must be csv or json")
		return
	}

	now := time.Now().UTC()
	var from, to time.Time

	fromStr := r.URL.Query().Get("from")
	toStr := r.URL.Query().Get("to")

	if fromStr != "" && toStr != "" {
		var err error
		from, err = time.Parse("2006-01-02", fromStr)
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, "INVALID_REQUEST", "invalid from date format, use YYYY-MM-DD")
			return
		}
		to, err = time.Parse("2006-01-02", toStr)
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, "INVALID_REQUEST", "invalid to date format, use YYYY-MM-DD")
			return
		}
		to = to.AddDate(0, 0, 1) // include the end date
	} else {
		days := 30
		if d := r.URL.Query().Get("days"); d != "" {
			if v, err := strconv.Atoi(d); err == nil && v > 0 && v <= 365 {
				days = v
			}
		}
		from = now.AddDate(0, 0, -days).Truncate(24 * time.Hour)
		to = now.AddDate(0, 0, 1).Truncate(24 * time.Hour)
	}

	dailyCosts, err := s.costStore.TotalByDateRange(from, to)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to query daily costs")
		return
	}

	type dailyEntry struct {
		Date    string  `json:"date"`
		CostUSD float64 `json:"cost_usd"`
	}

	entries := make([]dailyEntry, 0, len(dailyCosts))
	for _, dc := range dailyCosts {
		entries = append(entries, dailyEntry{
			Date:    dc.Date.Format("2006-01-02"),
			CostUSD: microToUSD(dc.CostMicrodollars),
		})
	}

	if format == "csv" {
		w.Header().Set("Content-Type", "text/csv")
		w.Header().Set("Content-Disposition", "attachment; filename=costs.csv")
		w.WriteHeader(http.StatusOK)

		cw := csv.NewWriter(w)
		_ = cw.Write([]string{"date", "cost_usd"})
		for _, e := range entries {
			_ = cw.Write([]string{e.Date, fmt.Sprintf("%.6f", e.CostUSD)})
		}
		cw.Flush()
		return
	}

	w.Header().Set("Content-Disposition", "attachment; filename=costs.json")
	writeJSON(w, http.StatusOK, entries)
}

var (
	costStreamPollInterval      = 5 * time.Second
	costStreamHeartbeatInterval = 30 * time.Second
)

func (s *Server) handleCostsStream(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeAPIError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
		return
	}
	if !s.authorizeRequest(r) {
		writeAPIError(w, http.StatusUnauthorized, "UNAUTHORIZED", "unauthorized")
		return
	}
	if s.costStore == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "UNAVAILABLE", "cost tracking not enabled")
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeAPIError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "stream unavailable")
		return
	}

	summary, err := s.buildCostSummary()
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to load cost data")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	lastToday := summary.TodayMicro
	lastWeek := summary.WeekMicro
	lastMonth := summary.MonthMicro

	if err := writeSSEEvent(w, flusher, "cost_summary", summary); err != nil {
		return
	}

	pollTicker := time.NewTicker(costStreamPollInterval)
	defer pollTicker.Stop()

	heartbeatTicker := time.NewTicker(costStreamHeartbeatInterval)
	defer heartbeatTicker.Stop()

	ctx := r.Context()
	emitIfChanged := func() error {
		next, err := s.buildCostSummary()
		if err != nil {
			logging.ForComponent(logging.CompWeb).Error("cost_stream_refresh_failed",
				slog.String("error", err.Error()))
			return nil
		}
		if next.TodayMicro == lastToday && next.WeekMicro == lastWeek && next.MonthMicro == lastMonth {
			return nil
		}
		if err := writeSSEEvent(w, flusher, "cost_summary", next); err != nil {
			return err
		}
		lastToday = next.TodayMicro
		lastWeek = next.WeekMicro
		lastMonth = next.MonthMicro
		return nil
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-heartbeatTicker.C:
			if err := writeSSEComment(w, flusher, "keepalive"); err != nil {
				return
			}
		case <-pollTicker.C:
			if err := emitIfChanged(); err != nil {
				return
			}
		}
	}
}

type costSummarySSE struct {
	TodayUSD   float64 `json:"today_usd"`
	WeekUSD    float64 `json:"week_usd"`
	MonthUSD   float64 `json:"month_usd"`
	TodayMicro int64   `json:"-"`
	WeekMicro  int64   `json:"-"`
	MonthMicro int64   `json:"-"`
}

func (s *Server) buildCostSummary() (*costSummarySSE, error) {
	today, err := s.costStore.TotalToday()
	if err != nil {
		return nil, err
	}
	week, err := s.costStore.TotalThisWeek()
	if err != nil {
		return nil, err
	}
	month, err := s.costStore.TotalThisMonth()
	if err != nil {
		return nil, err
	}
	return &costSummarySSE{
		TodayUSD:   microToUSD(today.TotalCostMicrodollars),
		WeekUSD:    microToUSD(week.TotalCostMicrodollars),
		MonthUSD:   microToUSD(month.TotalCostMicrodollars),
		TodayMicro: today.TotalCostMicrodollars,
		WeekMicro:  week.TotalCostMicrodollars,
		MonthMicro: month.TotalCostMicrodollars,
	}, nil
}

// MarshalJSON implements custom JSON serialization for costSummarySSE,
// excluding the internal micro fields.
func (c costSummarySSE) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		TodayUSD float64 `json:"today_usd"`
		WeekUSD  float64 `json:"week_usd"`
		MonthUSD float64 `json:"month_usd"`
	}{
		TodayUSD: c.TodayUSD,
		WeekUSD:  c.WeekUSD,
		MonthUSD: c.MonthUSD,
	})
}

func (s *Server) handleCostsGroups(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeAPIError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
		return
	}
	if !s.authorizeRequest(r) {
		writeAPIError(w, http.StatusUnauthorized, "UNAUTHORIZED", "unauthorized")
		return
	}
	if s.costStore == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "UNAVAILABLE", "cost tracking not enabled")
		return
	}

	period, err := dashboardCostPeriod(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "INVALID_REQUEST", err.Error())
		return
	}
	result, err := s.costStore.DashboardGroups(period)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to query costs")
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleCostsSessionDetail(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeAPIError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
		return
	}
	if !s.authorizeRequest(r) {
		writeAPIError(w, http.StatusUnauthorized, "UNAUTHORIZED", "unauthorized")
		return
	}
	if s.costStore == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "UNAVAILABLE", "cost tracking not enabled")
		return
	}

	sessionID := r.URL.Query().Get("id")
	if sessionID == "" {
		writeAPIError(w, http.StatusBadRequest, "INVALID_REQUEST", "missing id parameter")
		return
	}

	metrics, err := s.costStore.SessionMetrics(sessionID)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to query session")
		return
	}

	// Get daily breakdown for this session
	now := time.Now().UTC()
	from := now.AddDate(0, 0, -30).Truncate(24 * time.Hour)
	to := now.AddDate(0, 0, 1).Truncate(24 * time.Hour)
	daily, err := s.costStore.DailyBySession(sessionID, from, to)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to query session daily costs")
		return
	}

	childrenCostMicro, childrenCount, rollupErr := s.costStore.SessionSubtreeRollup(sessionID)
	if rollupErr != nil {
		childrenCostMicro = 0
		childrenCount = 0
	}

	type dailyEntry struct {
		Date    string  `json:"date"`
		CostUSD float64 `json:"cost_usd"`
	}
	dailyResult := make([]dailyEntry, 0, len(daily))
	for _, dc := range daily {
		dailyResult = append(dailyResult, dailyEntry{
			Date:    dc.Date.Format("2006-01-02"),
			CostUSD: microToUSD(dc.CostMicrodollars),
		})
	}

	modelResult := make(map[string]float64, len(metrics.Models))
	for model, micro := range metrics.Models {
		modelResult[model] = microToUSD(micro)
	}

	resp := map[string]any{
		"session_id":        sessionID,
		"cost_usd":          microToUSD(metrics.CostMicrodollars),
		"input_tokens":      metrics.InputTokens,
		"output_tokens":     metrics.OutputTokens,
		"cache_read":        metrics.CacheReadTokens,
		"cache_write":       metrics.CacheWriteTokens,
		"events":            metrics.EventCount,
		"daily":             dailyResult,
		"models":            modelResult,
		"cache_hit_rate":    metrics.CacheHitRate(),
		"children_cost_usd": microToUSD(childrenCostMicro),
		"children_count":    childrenCount,
	}
	if !metrics.FirstEventAt.IsZero() {
		resp["first_event_at"] = metrics.FirstEventAt.UTC().Format(time.RFC3339)
	}
	if !metrics.LastEventAt.IsZero() {
		resp["last_event_at"] = metrics.LastEventAt.UTC().Format(time.RFC3339)
	}
	if s.sessionActivityLoader != nil {
		if act := s.sessionActivityLoader(sessionID); act != nil {
			resp["activity"] = act
		}
	}

	writeJSON(w, http.StatusOK, resp)
}

// handleCostsBatch dispatches GET /api/costs/batch and POST /api/costs/batch.
// PERF-I: the POST form takes a JSON body {"ids":["sess1","sess2",...]}
// so large batches do not hit the 414 URI Too Long limit that the GET
// query-string form triggers once the sidebar grows past ~50 sessions.
// The GET form stays in place for one release as a backward-compat safety
// net; both forms reuse the same body-computation helper.
func (s *Server) handleCostsBatch(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.handleCostsBatchGET(w, r)
	case http.MethodPost:
		s.handleCostsBatchPOST(w, r)
	default:
		writeAPIError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
	}
}

func (s *Server) handleCostsBatchGET(w http.ResponseWriter, r *http.Request) {
	if !s.authorizeRequest(r) {
		writeAPIError(w, http.StatusUnauthorized, "UNAUTHORIZED", "unauthorized")
		return
	}
	if s.costStore == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"costs":   map[string]float64{},
			"metrics": map[string]batchSessionMetric{},
		})
		return
	}

	rawIDs := r.URL.Query().Get("ids")
	if rawIDs == "" {
		writeJSON(w, http.StatusOK, map[string]any{
			"costs":   map[string]float64{},
			"metrics": map[string]batchSessionMetric{},
		})
		return
	}

	ids := strings.Split(rawIDs, ",")
	sessionCosts, metrics := s.computeBatchCosts(ids)
	writeJSON(w, http.StatusOK, map[string]any{
		"costs":   sessionCosts,
		"metrics": metrics,
	})
}

// handleCostsBatchPOST is the PERF-I successor to the GET handler. Accepts
// { "ids": ["sess1", "sess2", ...] } in the JSON body to avoid 414 URI
// Too Long when many sessions are queried. The response shape is
// identical to the GET variant.
func (s *Server) handleCostsBatchPOST(w http.ResponseWriter, r *http.Request) {
	if !s.authorizeRequest(r) {
		writeAPIError(w, http.StatusUnauthorized, "UNAUTHORIZED", "unauthorized")
		return
	}
	if s.costStore == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"costs":   map[string]float64{},
			"metrics": map[string]batchSessionMetric{},
		})
		return
	}

	var req struct {
		IDs []string `json:"ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "INVALID_REQUEST", "invalid json body")
		return
	}
	if len(req.IDs) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{
			"costs":   map[string]float64{},
			"metrics": map[string]batchSessionMetric{},
		})
		return
	}
	sessionCosts, metrics := s.computeBatchCosts(req.IDs)
	writeJSON(w, http.StatusOK, map[string]any{
		"costs":   sessionCosts,
		"metrics": metrics,
	})
}

func (s *Server) computeBatchCosts(ids []string) (map[string]float64, map[string]batchSessionMetric) {
	const maxBatch = 200
	if len(ids) > maxBatch {
		ids = ids[:maxBatch]
	}
	batch, err := s.costStore.BatchSessionMetrics(ids)
	if err != nil {
		return map[string]float64{}, map[string]batchSessionMetric{}
	}
	sessionCosts := make(map[string]float64, len(batch))
	metrics := make(map[string]batchSessionMetric, len(batch))
	for id, m := range batch {
		usd := microToUSD(m.CostMicrodollars)
		sessionCosts[id] = usd
		metrics[id] = batchSessionMetric{
			CostUSD:      usd,
			Tokens:       m.TotalTokens(),
			CacheHitRate: m.CacheHitRate(),
			Events:       m.EventCount,
		}
	}
	return sessionCosts, metrics
}

func microToUSD(microdollars int64) float64 {
	return float64(microdollars) / 1_000_000
}

func init() {
	registerFeatureRoutes(func(s *Server, mux *http.ServeMux) {
		mux.HandleFunc("/api/costs/summary", s.handleCostsSummary)
		mux.HandleFunc("/api/costs/daily", s.handleCostsDaily)
		mux.HandleFunc("/api/costs/sessions", s.handleCostsSessions)
		mux.HandleFunc("/api/costs/models", s.handleCostsModels)
		mux.HandleFunc("/api/costs/export", s.handleCostsExport)
		mux.HandleFunc("/api/costs/groups", s.handleCostsGroups)
		mux.HandleFunc("/api/costs/session", s.handleCostsSessionDetail)
		mux.HandleFunc("/api/costs/batch", s.handleCostsBatch)
		mux.HandleFunc("/api/costs/stream", s.handleCostsStream)
	})
}

func dashboardCostPeriod(r *http.Request) (string, error) {
	period := r.URL.Query().Get("period")
	if period == "" {
		period = "all"
	}
	return period, costs.ValidateCostPeriod(period)
}
