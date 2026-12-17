// RightRail.js -- Configurable session detail rail (right side).
//
// Cards: Overview, Usage, MCPs, Skills, Children, Events. User toggles which
// are visible in the rail-add picker at the bottom.
//
// The Children card renders explicitly delegated child-session topology. The
// tree is built client-side from the same menuModelSignal that drives
// the session list, so it stays in sync with SSE menu updates for free.
// The Go endpoint at GET /api/sessions/{id}/children exposes the same
// shape for direct API consumers and lives in handlers_children.go.
//
// The Usage card reads session.cost, which sessionCosts.js hydrates from
// /api/costs/batch. The Events card lists the watcher events routed to the
// session, from /api/watchers/status. MCPs / Skills still render a
// "TUI-only" hint because their APIs are not wired through the rail.
import { html } from 'htm/preact'
import { signal } from '@preact/signals'
import { menuModelSignal } from './dataModel.js'
import { selectedIdSignal, selectedGroupSignal } from './state.js'
import { rightRailPanelsSignal } from './uiState.js'
import { usePolledJSON } from './panes/usePolledJSON.js'
import { formatRelativeTime } from './timeFmt.js'

// Module-scope signal so collapsed state survives RightRail re-mounts
// (e.g. when the user switches between sessions and back). Keyed by
// session id so each conductor remembers its own expanded set.
const collapsedNodesSignal = signal({})

const AVAIL_PANELS = [
  { id: 'overview', label: 'Overview' },
  { id: 'usage',    label: 'Usage & activity' },
  { id: 'mcps',     label: 'MCPs' },
  { id: 'skills',   label: 'Skills' },
  { id: 'children', label: 'Children' },
  { id: 'events',   label: 'Events (watcher)' },
]

function Card({ title, badge, testid, children }) {
  return html`
    <div class="card" data-testid=${testid}>
      <div class="card-head">
        <span class="name">${title}</span>
        ${badge && html`<span class="pill">${badge}</span>`}
      </div>
      <div class="card-body">${children}</div>
    </div>
  `
}

function NoData({ msg }) {
  return html`<div style="font-family: var(--mono); font-size: 11px; color: var(--muted);">${msg}</div>`
}

// Build the conductor → children adjacency map once per render. Cycles
// (corrupt parent pointers) are broken by a visited set so the tree
// builder cannot loop forever — mirrors the Go handler's defense.
function buildChildrenTree(rootId, sessions) {
  const byParent = new Map()
  for (const s of sessions) {
    const p = s.raw && s.raw.parentSessionId
    if (!p) continue
    if (!byParent.has(p)) byParent.set(p, [])
    byParent.get(p).push(s)
  }
  const visited = new Set([rootId])
  const walk = (id) => {
    const kids = byParent.get(id) || []
    return kids
      .filter((k) => {
        if (visited.has(k.id)) return false
        visited.add(k.id)
        return true
      })
      .map((k) => ({ session: k, children: walk(k.id) }))
  }
  return walk(rootId)
}

// Renders one node + its descendants. Leaf nodes hide the disclosure
// triangle; non-leaf nodes show ▾/▸ and toggle via collapsedNodesSignal.
function ChildNode({ node, depth, rootId }) {
  const collapsed = collapsedNodesSignal.value
  const key = rootId + ':' + node.session.id
  const isOpen = !collapsed[key]
  const hasKids = node.children.length > 0
  const toggle = () => {
    collapsedNodesSignal.value = { ...collapsed, [key]: isOpen }
  }
  return html`
    <div class="child-node" data-session-id=${node.session.id} data-depth=${depth}
         style="font-family: var(--mono); font-size: 11px; line-height: 1.7; padding-left: ${depth * 12}px;">
      <span class="child-row" style="display: inline-flex; align-items: center; gap: 4px;">
        <span class="child-toggle"
              onClick=${hasKids ? toggle : null}
              style=${`width: 10px; display: inline-block; cursor: ${hasKids ? 'pointer' : 'default'}; color: var(--muted);`}>
          ${hasKids ? (isOpen ? '▾' : '▸') : ' '}
        </span>
        <span class="child-status pill" data-status=${node.session.status}
              style="font-size: 9px; padding: 0 4px;">${node.session.status}</span>
        <span class="child-title" style="color: var(--text-hi);">${node.session.title}</span>
        ${node.session.tool && html`<span class="child-tool" style="color: var(--muted);">· ${node.session.tool}</span>`}
      </span>
      ${hasKids && isOpen && node.children.map((kid) => html`
        <${ChildNode} key=${kid.session.id} node=${kid} depth=${depth + 1} rootId=${rootId}/>
      `)}
    </div>
  `
}

const EVENTS_POLL_MS = 30000
const USAGE_POLL_MS = 30000

function formatTokens(n) {
  const v = Number(n) || 0
  if (v >= 1_000_000) return `${(v / 1_000_000).toFixed(1)}M`
  if (v >= 1_000) return `${(v / 1_000).toFixed(1)}k`
  return `${Math.round(v)}`
}

function formatDuration(ms) {
  if (!Number.isFinite(ms) || ms < 0) return '—'
  const secs = Math.round(ms / 1000)
  if (secs < 60) return `${secs}s`
  const mins = Math.floor(secs / 60)
  const remSecs = secs % 60
  if (mins < 60) return remSecs > 0 ? `${mins}m ${remSecs}s` : `${mins}m`
  const hrs = Math.floor(mins / 60)
  const remMins = mins % 60
  return remMins > 0 ? `${hrs}h ${remMins}m` : `${hrs}h`
}

function SessionUsage({ session }) {
  const { data } = usePolledJSON(
    `/api/costs/session?id=${encodeURIComponent(session.id)}`,
    USAGE_POLL_MS,
  )

  if (!data) {
    if (session.cost <= 0 && session.tokens <= 0) {
      return html`<${NoData} msg="cost data not available for this session"/>`
    }
    return html`
      ${session.cost > 0 && html`
        <div class="kv"><span class="k">cost</span><span class="v ok">$${session.cost.toFixed(2)}</span></div>`}
      ${session.tokens > 0 && html`
        <div class="kv"><span class="k">tokens</span><span class="v">${formatTokens(session.tokens)}</span></div>`}
    `
  }

  const costUSD = Number(data.cost_usd) || 0
  const inTok = Number(data.input_tokens) || 0
  const outTok = Number(data.output_tokens) || 0
  const cacheR = Number(data.cache_read) || 0
  const cacheW = Number(data.cache_write) || 0
  const totalTokens = inTok + outTok + cacheR + cacheW
  const childrenCount = Number(data.children_count) || 0
  const childrenCost = Number(data.children_cost_usd) || 0
  const modelEntries = Object.entries(data.models || {}).sort((a, b) => (b[1] || 0) - (a[1] || 0))

  if (costUSD <= 0 && totalTokens <= 0 && childrenCount <= 0 && !data.activity) {
    return html`<${NoData} msg="cost data not available for this session"/>`
  }

  let spanLabel = ''
  if (data.first_event_at && data.last_event_at && data.events > 0) {
    const startMs = Date.parse(data.first_event_at)
    const endMs = Date.parse(data.last_event_at)
    if (Number.isFinite(startMs) && Number.isFinite(endMs) && endMs >= startMs) {
      const spanMs = endMs - startMs
      const avgMs = spanMs / data.events
      spanLabel = spanMs > 0
        ? `${formatDuration(spanMs)} · ${formatDuration(avgMs)}/turn`
        : `${data.events} ${data.events === 1 ? 'event' : 'events'}`
    }
  }

  const act = data.activity

  return html`
    <div class="kv" data-testid="rail-usage-cost">
      <span class="k">cost</span>
      <span class="v ok">
        $${costUSD.toFixed(2)}${childrenCount > 0 ? ` + $${childrenCost.toFixed(2)} (${childrenCount} ${childrenCount === 1 ? 'child' : 'children'})` : ''}
      </span>
    </div>
    ${totalTokens > 0 && html`
      <div class="kv" data-testid="rail-usage-tokens" title=${`in ${inTok} / out ${outTok} / cache R ${cacheR} / W ${cacheW}`}>
        <span class="k">tokens</span>
        <span class="v">${formatTokens(inTok)} / ${formatTokens(outTok)} / ${formatTokens(cacheR)}R / ${formatTokens(cacheW)}W</span>
      </div>
      <div class="kv" data-testid="rail-usage-cache">
        <span class="k">cache hit</span>
        <span class="v">${Math.round((Number(data.cache_hit_rate) || 0) * 100)}%</span>
      </div>
    `}
    ${modelEntries.map(([model, usd]) => html`
      <div class="kv" key=${'model:' + model} data-testid="rail-usage-model">
        <span class="k" title=${model}>${model}</span>
        <span class="v">$${(Number(usd) || 0).toFixed(2)}</span>
      </div>
    `)}
    ${spanLabel && html`
      <div class="kv" data-testid="rail-usage-span">
        <span class="k">span</span>
        <span class="v">${spanLabel}</span>
      </div>
    `}
    ${act && html`
      <div class="kv" data-testid="rail-usage-activity">
        <span class="k">activity</span>
        <span class="v">${act.tool_calls || 0} tools · ${act.errors || 0} err · ${act.compacts || 0} compacts</span>
      </div>
    `}
  `
}

// sessionEvents picks the watcher events routed to one session, newest first.
export function sessionEvents(watchers, sessionId) {
  const out = []
  for (const w of watchers || []) {
    for (const e of w.events || []) {
      if (e.sessionId === sessionId) out.push({ ...e, watcher: w.name })
    }
  }
  return out.sort((a, b) => (a.at < b.at ? 1 : a.at > b.at ? -1 : 0))
}

function SessionEvents({ sessionId }) {
  const { data, error } = usePolledJSON('/api/watchers/status', EVENTS_POLL_MS)
  if (!data) return html`<${NoData} msg=${error ? `watcher events unavailable: ${error}` : 'loading watcher events…'}/>`
  const events = sessionEvents(data.watchers, sessionId)
  if (events.length === 0) return html`<${NoData} msg="No watcher events routed to this session."/>`
  return events.map((e, i) => html`
    <div class="kv" key=${i} title=${`${e.watcher}: ${e.sender}`}>
      <span class="k">${formatRelativeTime(e.at)}</span><span class="v">${e.subject || e.sender}</span>
    </div>`)
}

function ChildrenTree({ rootId, sessions }) {
  const tree = buildChildrenTree(rootId, sessions)
  if (tree.length === 0) {
    return html`<${NoData} msg="No child sessions yet."/>`
  }
  return html`
    <div class="children-tree" data-children-count=${tree.length}>
      ${tree.map((node) => html`
        <${ChildNode} key=${node.session.id} node=${node} depth=${0} rootId=${rootId}/>
      `)}
    </div>
  `
}

export function RightRail() {
  const { sessions } = menuModelSignal.value
  const selected = selectedIdSignal.value
  const selectedGroup = selectedGroupSignal.value
  const panels = rightRailPanelsSignal.value

  // The rail is session-scoped; a selected group has no session to describe.
  // Say so instead of falling back to sessions[0].
  if (selectedGroup) {
    return html`
      <div class="rightrail" data-testid="right-rail">
        <div class="rail-head"><span class="t">SESSION</span></div>
        <div class="rail-body">
          <div style="padding: 18px; font-family: var(--mono); font-size: 11px; color: var(--muted);">
            group selected — pick a session to see its details
          </div>
        </div>
      </div>
    `
  }

  // Only the selected session: with nothing selected the rail says so rather
  // than describing (and offering actions for) the first session of the list.
  const session = selected ? sessions.find(s => s.id === selected) : null

  if (!session) {
    return html`
      <div class="rightrail" data-testid="right-rail">
        <div class="rail-head"><span class="t">SESSION</span></div>
        <div class="rail-body">
          <div style="padding: 18px; font-family: var(--mono); font-size: 11px; color: var(--muted);">
            no session selected
          </div>
        </div>
      </div>
    `
  }

  const togglePanel = (id) => {
    rightRailPanelsSignal.value = { ...panels, [id]: !panels[id] }
  }

  return html`
    <div class="rightrail" data-testid="right-rail">
      <div class="rail-head">
        <span class="t">SESSION</span>
        <div class="spacer"/>
        <span class="t" style="color: var(--text-hi);">${session.title}</span>
      </div>
      <div class="rail-body">
        ${panels.overview && html`
          <${Card} title="OVERVIEW" badge=${session.status} testid="rail-card-overview">
            <div class="kv"><span class="k">kind</span><span class="v">${session.kind}</span></div>
            <div class="kv"><span class="k">tool</span><span class="v">${session.tool || '—'}</span></div>
            ${session.model && html`
              <div class="kv"><span class="k">model</span><span class="v">${session.model}</span></div>`}
            ${session.modelVersion && html`
              <div class="kv"><span class="k">version</span><span class="v">${session.modelVersion}</span></div>`}
            ${session.modelId && html`
              <div class="kv"><span class="k">model id</span><span class="v" title=${session.modelId}>${session.modelId}</span></div>`}
            <div class="kv"><span class="k">group</span><span class="v">${session.group || '—'}</span></div>
            ${session.branch && session.branch !== '—' && html`
              <div class="kv"><span class="k">branch</span><span class="v">${session.branch}</span></div>`}
            ${session.path && html`
              <div class="kv"><span class="k">path</span><span class="v" title=${session.path}>${session.path}</span></div>`}
            ${session.sandbox && html`<div class="kv"><span class="k">sandbox</span><span class="v warn">docker</span></div>`}
            ${session.worktree && html`<div class="kv"><span class="k">worktree</span><span class="v ok">yes</span></div>`}
            ${Object.keys(session.hints || {}).sort().map(k => html`
              <div class="kv hint" key=${'hint:' + k} data-testid=${`rail-hint-${k}`}>
                <span class="k">${k}</span><span class="v" title=${session.hints[k]}>${session.hints[k]}</span>
              </div>`)}
            ${(session.tags || []).length > 0 && html`
              <div class="kv hint" data-testid="rail-hint-tags"><span class="k">tags</span><span class="v">${session.tags.join(', ')}</span></div>`}
          </${Card}>
        `}
        ${panels.usage && html`
          <${Card} title="USAGE" testid="rail-card-usage">
            <${SessionUsage} key=${session.id} session=${session}/>
          </${Card}>
        `}
        ${panels.mcps && html`
          <${Card} title="MCPS" testid="rail-card-mcps">
            <${NoData} msg="MCP attachments not exposed via web API. Use TUI (m key)."/>
          </${Card}>
        `}
        ${panels.skills && html`
          <${Card} title="SKILLS" testid="rail-card-skills">
            <${NoData} msg="Skill attachments not exposed via web API. Use TUI (s key)."/>
          </${Card}>
        `}
        ${panels.children && (session.kind === 'conductor' || sessions.some(s => s.raw?.parentSessionId === session.id)) && html`
          <${Card} title="CHILDREN" testid="rail-card-children">
            <${ChildrenTree} rootId=${session.id} sessions=${sessions}/>
          </${Card}>
        `}
        ${panels.events && html`
          <${Card} title="EVENTS" testid="rail-card-events">
            <${SessionEvents} sessionId=${session.id}/>
          </${Card}>
        `}
        <div class="rail-add">
          <div>Right-rail panels</div>
          <div class="opts">
            ${AVAIL_PANELS.map(p => html`
              <span key=${p.id}
                    data-testid=${`rail-panel-toggle-${p.id}`}
                    class=${`opt ${panels[p.id] ? 'on' : ''}`}
                    onClick=${() => togglePanel(p.id)}>
                ${p.label}
              </span>
            `)}
          </div>
        </div>
      </div>
    </div>
  `
}
