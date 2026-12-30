// panes/ConductorPane.js -- Live conductor view from GET /api/conductor/status:
// the bridge and notifier daemons, and each configured conductor with its
// session state and heartbeat.
import { html } from 'htm/preact'
import { Dot } from '../icons.js'
import { selectSession, openTab } from '../state.js'
import { usePolledJSON } from './usePolledJSON.js'

const POLL_MS = 10000

function DaemonRow({ label, running }) {
  return html`
    <div class="kv"><span class="k">${label}</span>
      <span class=${`v ${running ? 'ok' : 'err'}`}>${running ? 'running' : 'stopped'}</span></div>
  `
}

function heartbeatLabel(hb) {
  if (!hb.enabled) return 'off'
  const every = hb.intervalMinutes > 0 ? `every ${hb.intervalMinutes}m` : 'timer off'
  return hb.idleMinutes > 0 ? `${every}, pauses after ${hb.idleMinutes}m idle` : every
}

function ConductorCard({ c }) {
  const hb = c.heartbeat
  return html`
    <div class="card" data-testid=${`conductor-${c.name}`}>
      <div class="card-head">
        <${Dot} status=${c.status === 'absent' ? 'stopped' : c.status}/>
        <span class="name">${c.name}</span>
        <span class="pill">${c.status}</span>
      </div>
      <div class="card-body">
        ${c.description && html`<div class="kv"><span class="k">about</span><span class="v" title=${c.description}>${c.description}</span></div>`}
        <div class="kv"><span class="k">agent</span><span class="v">${c.agent}</span></div>
        ${c.substate && html`<div class="kv"><span class="k">substate</span><span class="v">${c.substate}</span></div>`}
        <div class="kv"><span class="k">heartbeat</span>
          <span class=${`v ${hb.daemonStale ? 'warn' : ''}`}>${heartbeatLabel(hb)}${hb.daemonStale ? ' (stale timer: re-run setup)' : ''}</span></div>
        ${c.sessionId && html`
          <div class="kv"><span class="k">session</span>
            <span class="v"><a href=${`/s/${c.sessionId}`} onClick=${e => { e.preventDefault(); openSession(c.sessionId) }}>${c.title}</a></span></div>`}
      </div>
    </div>
  `
}

function openSession(id) {
  selectSession(id)
  openTab('terminal')
}

export function ConductorPane() {
  const { data, error } = usePolledJSON('/api/conductor/status', POLL_MS)
  if (!data) {
    return html`<div class="costs"><div class="card"><div class="card-body">
      <div class="kv"><span class="k">${error ? 'error' : 'loading'}</span><span class="v">${error || 'conductor status…'}</span></div>
    </div></div></div>`
  }
  return html`
    <div class="costs" data-testid="conductor-pane">
      ${error && html`<div class="kv"><span class="k">refresh failed</span><span class="v err">${error}</span></div>`}
      <div class="card">
        <div class="card-head"><span class="name">DAEMONS</span><span class="pill">${data.profile}</span></div>
        <div class="card-body">
          <${DaemonRow} label="bridge" running=${data.bridgeRunning}/>
          <${DaemonRow} label="notifier" running=${data.notifierRunning}/>
        </div>
      </div>
      ${data.conductors.length === 0
        ? html`<div class="card"><div class="card-body">
            <div class="kv"><span class="k">none</span><span class="v">run agent-deck conductor setup &lt;name&gt; to add one</span></div>
          </div></div>`
        : data.conductors.map(c => html`<${ConductorCard} key=${c.name} c=${c}/>`)}
    </div>
  `
}
