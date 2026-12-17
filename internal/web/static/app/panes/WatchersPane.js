// panes/WatchersPane.js -- Live watcher view from GET /api/watchers/status:
// each watcher with its health and its latest routed events.
import { html } from 'htm/preact'
import { formatRelativeTime } from '../timeFmt.js'
import { usePolledJSON } from './usePolledJSON.js'

const POLL_MS = 15000
const HEALTH_CLASS = { healthy: 'ok', warning: 'warn', error: 'err' }

function WatcherCard({ w }) {
  return html`
    <div class="card" data-testid=${`watcher-${w.name}`}>
      <div class="card-head">
        <span class="name">${w.name}</span>
        <span class="pill">${w.type}</span>
        <span class="pill">${w.status}</span>
      </div>
      <div class="card-body">
        <div class="kv"><span class="k">health</span>
          <span class=${`v ${HEALTH_CLASS[w.health] || ''}`}>${w.health}${w.errorCount > 0 ? ` (${w.errorCount} errors)` : ''}</span></div>
        ${w.conductor && html`<div class="kv"><span class="k">conductor</span><span class="v">${w.conductor}</span></div>`}
        ${w.lastEventAt && html`<div class="kv"><span class="k">last event</span><span class="v">${formatRelativeTime(w.lastEventAt)}</span></div>`}
        ${w.events.length === 0
          ? html`<div class="kv"><span class="k">events</span><span class="v">none yet</span></div>`
          : w.events.map((e, i) => html`
            <div class="kv" key=${i} title=${`${e.sender} → ${e.routedTo || 'unrouted'}`}>
              <span class="k">${formatRelativeTime(e.at)}</span>
              <span class="v">${e.subject || e.sender}</span>
            </div>`)}
      </div>
    </div>
  `
}

export function WatchersPane() {
  const { data, error } = usePolledJSON('/api/watchers/status', POLL_MS)
  if (!data) {
    return html`<div class="costs"><div class="card"><div class="card-body">
      <div class="kv"><span class="k">${error ? 'error' : 'loading'}</span><span class="v">${error || 'watchers…'}</span></div>
    </div></div></div>`
  }
  return html`
    <div class="costs" data-testid="watchers-pane">
      ${error && html`<div class="kv"><span class="k">refresh failed</span><span class="v err">${error}</span></div>`}
      ${data.watchers.length === 0
        ? html`<div class="card"><div class="card-body">
            <div class="kv"><span class="k">none</span><span class="v">run agent-deck watcher create to add one</span></div>
          </div></div>`
        : data.watchers.map(w => html`<${WatcherCard} key=${w.name} w=${w}/>`)}
    </div>
  `
}
