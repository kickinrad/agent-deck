// CostDashboard.js -- In-app cost dashboard tab (Preact component)
// Replaces the standalone /costs page as an in-app tab with summary cards and Chart.js charts.
import { html } from 'htm/preact'
import { useEffect, useRef, useState } from 'preact/hooks'
import { apiFetch } from './api.js'

// Lazy-loader for Chart.js UMD bundle (issue #1022 part 2). Chart.js is
// ~206 KB and only the Costs route consumes it, so it must not ship in
// the initial payload. The first call injects a <script> tag pointing at
// the same /static/chart.umd.min.js asset the eager <script> used to
// load; subsequent calls return the cached promise so concurrent mounts
// don't race or re-fetch. Resolves with window.Chart once the global is
// set, or rejects if the script tag errors.
let chartLoaderPromise = null
function loadChartJs() {
  if (typeof window === 'undefined') return Promise.reject(new Error('no window'))
  if (window.Chart) return Promise.resolve(window.Chart)
  if (chartLoaderPromise) return chartLoaderPromise
  chartLoaderPromise = new Promise((resolve, reject) => {
    const s = document.createElement('script')
    s.src = '/static/chart.umd.min.js'
    s.async = true
    s.onload = () => {
      if (window.Chart) resolve(window.Chart)
      else reject(new Error('chart.umd.min.js loaded but window.Chart missing'))
    }
    s.onerror = () => {
      chartLoaderPromise = null
      reject(new Error('failed to load chart.umd.min.js'))
    }
    document.head.appendChild(s)
  })
  return chartLoaderPromise
}

// POL-5 (Phase 9, plan 02): locale-aware currency formatting. Constructed
// once at module load — Intl.NumberFormat is non-trivial to build (reads
// ICU data) and the user's locale does not change during a session. Both
// the summary card fmt() helper and the Chart.js y-axis tick callback
// delegate to this instance so they never drift. Currency stays USD
// regardless of locale (no conversion) — only symbol placement, digit
// grouping, and decimal separator follow navigator.language.
const currencyFormatter = new Intl.NumberFormat(navigator.language, {
  style: 'currency',
  currency: 'USD',
})

function fmt(v) {
  return currencyFormatter.format(v || 0)
}

function fmtTokens(n) {
  const v = Number(n) || 0
  if (v >= 1_000_000) return `${(v / 1_000_000).toFixed(1)}M`
  if (v >= 1_000) return `${(v / 1_000).toFixed(1)}k`
  return `${Math.round(v)}`
}

function cacheHitPct(input, cacheRead, cacheWrite) {
  const inTok = Number(input) || 0
  const readTok = Number(cacheRead) || 0
  const writeTok = Number(cacheWrite) || 0
  const denom = inTok + readTok + writeTok
  if (denom <= 0 || readTok <= 0) return '—'
  return `${Math.round((readTok / denom) * 100)}%`
}

const PERIODS = [
  { id: 'today', label: 'Today' },
  { id: '7d',    label: '7d' },
  { id: '30d',   label: '30d' },
  { id: 'all',   label: 'All' },
]

// readChartTheme reads chart palette CSS variables from the document root.
// Variables are defined in internal/web/static/styles.src.css under :root
// (light) and html.dark (dark override). The MutationObserver wired up
// inside CostDashboard's useEffect re-runs buildCharts() whenever the
// theme class on <html> changes, so this helper produces the live palette.
// Per BUG #13 / UX-02 — replaces the legacy CHART_COLORS constant + isDark
// ternary that hardcoded every chart color in JS.
function readChartTheme() {
  const cs = getComputedStyle(document.documentElement)
  const v = (name, fallback) => (cs.getPropertyValue(name).trim() || fallback)
  return {
    text:        v('--chart-text',         '#6b7280'),
    grid:        v('--chart-grid',         '#e5e7eb'),
    legend:      v('--chart-legend',       '#374151'),
    primary:     v('--chart-primary',      '#2959aa'),
    primaryFill: v('--chart-primary-fill', 'rgba(41, 89, 170, 0.1)'),
    categorical: [
      v('--chart-categorical-1', '#7aa2f7'),
      v('--chart-categorical-2', '#bb9af7'),
      v('--chart-categorical-3', '#7dcfff'),
      v('--chart-categorical-4', '#9ece6a'),
      v('--chart-categorical-5', '#e0af68'),
      v('--chart-categorical-6', '#f7768e'),
      v('--chart-categorical-7', '#73daca'),
      v('--chart-categorical-8', '#ff9e64'),
    ],
  }
}

export function CostDashboard() {
  const [summary, setSummary] = useState(null)
  const [error, setError] = useState(null)
  const [loading, setLoading] = useState(true)
  const [period, setPeriod] = useState('all')
  const [topSessions, setTopSessions] = useState([])

  const dailyCanvasRef = useRef(null)
  const modelCanvasRef = useRef(null)
  const dailyChartRef = useRef(null)
  const modelChartRef = useRef(null)

  // Load summary cards
  useEffect(() => {
    apiFetch('GET', '/api/costs/summary')
      .then(data => {
        setSummary(data)
        setLoading(false)
      })
      .catch(err => {
        setError(err.message || 'Failed to load cost data')
        setLoading(false)
      })
  }, [])

  // Build charts and top sessions table after loading (and whenever period changes)
  useEffect(() => {
    if (loading || error) return
    if (!dailyCanvasRef.current || !modelCanvasRef.current) return

    let cancelled = false

    async function buildCharts() {
      try {
        const periodQuery = encodeURIComponent(period)
        const [Chart, dailyData, modelsData, sessionsData] = await Promise.all([
          loadChartJs().catch(() => null),
          apiFetch('GET', '/api/costs/daily?days=30').catch(() => []),
          apiFetch('GET', `/api/costs/models?period=${periodQuery}`).catch(() => ({})),
          apiFetch('GET', `/api/costs/sessions?period=${periodQuery}&limit=20`).catch(() => []),
        ])

        if (cancelled) return

        setTopSessions(Array.isArray(sessionsData) ? sessionsData : [])
        if (!Chart) return

        // Destroy old chart instances before creating new ones
        if (dailyChartRef.current) {
          dailyChartRef.current.destroy()
          dailyChartRef.current = null
        }
        if (modelChartRef.current) {
          modelChartRef.current.destroy()
          modelChartRef.current = null
        }

        if (!dailyCanvasRef.current || !modelCanvasRef.current) return

        // Theme-aware chart colors read from CSS custom properties on
        // document.documentElement. The MutationObserver below re-runs
        // buildCharts() whenever the `dark` class toggles, so this read
        // always reflects the active theme without a page reload.
        const t = readChartTheme()

        const dates = dailyData || []
        const labels = dates.map(d => d.date.slice(5))
        const costs = dates.map(d => d.cost_usd)

        dailyChartRef.current = new Chart(dailyCanvasRef.current, {
          type: 'line',
          data: {
            labels,
            datasets: [{
              label: 'Daily Cost ($)',
              data: costs,
              borderColor: t.primary,
              backgroundColor: t.primaryFill,
              fill: true,
              tension: 0.3,
            }],
          },
          options: {
            responsive: true,
            plugins: { legend: { display: false } },
            scales: {
              x: { ticks: { color: t.text }, grid: { color: t.grid } },
              y: {
                ticks: { color: t.text, callback: v => currencyFormatter.format(v || 0) },
                grid: { color: t.grid },
              },
            },
          },
        })

        const modelEntries = Object.entries(modelsData || {}).sort((a, b) => (b[1] || 0) - (a[1] || 0))
        const mLabels = modelEntries.map(([k]) => k)
        const mData = modelEntries.map(([, v]) => v)

        modelChartRef.current = new Chart(modelCanvasRef.current, {
          type: 'doughnut',
          data: {
            labels: mLabels,
            datasets: [{
              data: mData,
              backgroundColor: t.categorical.slice(0, mLabels.length),
            }],
          },
          options: {
            responsive: true,
            plugins: {
              legend: {
                position: 'bottom',
                labels: { color: t.legend, font: { size: 11 } },
              },
            },
          },
        })
      } catch (_err) {
        // Charts are optional; summary cards still display
      }
    }

    buildCharts()

    // Re-build charts when the theme class on <html> changes (BUG #13 / UX-02).
    // The MutationObserver replaces the previous theme signal dep — the root
    // element class is the source of truth for theme, and reading via
    // getComputedStyle gives Chart.js the new CSS variable values without
    // requiring the parent to re-mount the component.
    const observer = new MutationObserver(() => {
      buildCharts()
    })
    observer.observe(document.documentElement, { attributes: true, attributeFilter: ['class'] })

    return () => {
      cancelled = true
      observer.disconnect()
    }
  }, [loading, error, period])

  // Cleanup chart instances on unmount
  useEffect(() => {
    return () => {
      if (dailyChartRef.current) {
        dailyChartRef.current.destroy()
        dailyChartRef.current = null
      }
      if (modelChartRef.current) {
        modelChartRef.current.destroy()
        modelChartRef.current = null
      }
    }
  }, [])

  if (loading) {
    return html`
      <div style="padding: 18px; font-family: var(--mono); font-size: 12px; color: var(--muted);">
        Loading cost data…
      </div>
    `
  }

  if (error) {
    return html`
      <div class="chart-card" style="margin: 14px;">
        <div class="title">Cost tracking unavailable</div>
        <div style="font-family: var(--mono); font-size: 12px; color: var(--text-dim); line-height: 1.6;">
          Start agent-deck with the cost tracker enabled to see spend, daily history, and per-model
          breakdowns here. The fixture binary intentionally runs without it.
        </div>
      </div>
    `
  }

  const todayDelta = summary.today_tokens > 0
    ? `${summary.today_events} events · ${Math.round((Number(summary.today_cache_hit_rate) || 0) * 100)}% cache`
    : `${summary.today_events} events`

  return html`
    <div style="display: flex; flex-direction: column; gap: 12px; flex: 1; min-height: 0; overflow: auto;">
      <div class="stat-grid">
        <div class="stat">
          <div class="lab">TODAY</div>
          <div class="val">${fmt(summary.today_usd)}</div>
          <div class="delta">${todayDelta}</div>
        </div>
        <div class="stat">
          <div class="lab">THIS WEEK</div>
          <div class="val">${fmt(summary.week_usd)}</div>
          <div class="delta">${summary.week_events} events</div>
        </div>
        <div class="stat">
          <div class="lab">THIS MONTH</div>
          <div class="val">${fmt(summary.month_usd)}</div>
          <div class="delta">${summary.month_events} events</div>
        </div>
        <div class="stat">
          <div class="lab">PROJECTED</div>
          <div class="val">${fmt(summary.projected_usd)}</div>
          <div class="delta">based on 7-day avg</div>
        </div>
      </div>
      <div style="display: flex; align-items: center; justify-content: flex-end; gap: 6px;" role="group" aria-label="Cost breakdown period" data-testid="cost-period-switcher">
        ${PERIODS.map(p => html`
          <button
            key=${p.id}
            type="button"
            data-testid=${`cost-period-${p.id}`}
            aria-pressed=${period === p.id}
            onClick=${() => setPeriod(p.id)}
            style=${`font-family: var(--mono); font-size: 11px; padding: 4px 10px; border-radius: 4px; border: 1px solid ${period === p.id ? 'var(--accent)' : 'var(--border)'}; background: ${period === p.id ? 'var(--accent)' : 'var(--panel-2)'}; color: ${period === p.id ? 'var(--bg)' : 'var(--text)'}; cursor: pointer;`}
          >
            ${p.label}
          </button>
        `)}
      </div>
      <div style="display: grid; grid-template-columns: 2fr 1fr; gap: 12px;">
        <div class="chart-card">
          <div class="title">Daily spend · last 30 days</div>
          <canvas ref=${dailyCanvasRef}></canvas>
        </div>
        <div class="chart-card">
          <div class="title">Cost by model (${period})</div>
          <canvas ref=${modelCanvasRef}></canvas>
        </div>
      </div>
      <div class="chart-card" data-testid="cost-top-sessions">
        <div class="title">Top sessions (${period})</div>
        ${topSessions.length === 0
          ? html`<div style="font-family: var(--mono); font-size: 11px; color: var(--muted);">No sessions with recorded spend in this period.</div>`
          : html`
            <table class="list-table">
              <thead>
                <tr>
                  <th>Title</th>
                  <th>Model</th>
                  <th style="text-align: right;">Tokens</th>
                  <th style="text-align: right;">Cache %</th>
                  <th style="text-align: right;">Cost</th>
                </tr>
              </thead>
              <tbody>
                ${topSessions.map(s => {
                  const totalTok = (s.input_tokens || 0) + (s.output_tokens || 0) + (s.cache_read || 0) + (s.cache_write || 0)
                  return html`
                    <tr key=${s.session_id}>
                      <td>${s.title || s.session_id}</td>
                      <td style="font-family: var(--mono); font-size: 11px; color: var(--muted);">${s.model || '—'}</td>
                      <td class="num">${fmtTokens(totalTok)}</td>
                      <td class="num">${cacheHitPct(s.input_tokens, s.cache_read, s.cache_write)}</td>
                      <td class="num">${fmt(s.cost_usd)}</td>
                    </tr>
                  `
                })}
              </tbody>
            </table>
          `}
      </div>
    </div>
  `
}
