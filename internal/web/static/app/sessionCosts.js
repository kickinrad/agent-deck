// sessionCosts.js -- Keeps sessionCostsSignal (sessionId -> USD) filled from
// POST /api/costs/batch, so the sidebar cost column, the fleet total and the
// right rail's Usage card show real numbers. It refetches when the set of
// session ids changes and on a slow timer, since costs grow while sessions
// run. A failed fetch keeps the last known costs.
import { effect } from '@preact/signals'
import { apiFetch } from './api.js'
import { sessionsSignal, sessionCostsSignal, sessionMetricsSignal } from './state.js'

const REFRESH_MS = 60000

// sessionIds lists the ids of the session items in a menu snapshot.
export function sessionIds(items) {
  return (items || []).filter(it => it && it.type === 'session' && it.session?.id).map(it => it.session.id)
}

export async function hydrateSessionCosts(ids) {
  if (ids.length === 0) {
    sessionCostsSignal.value = {}
    sessionMetricsSignal.value = {}
    return
  }
  try {
    const data = await apiFetch('POST', '/api/costs/batch', { ids }, { quiet: true })
    sessionCostsSignal.value = data.costs || {}
    sessionMetricsSignal.value = data.metrics || {}
  } catch (_) {
    // Keep the last known costs; the next tick retries.
  }
}

// startSessionCostHydration runs until the returned stop function is called.
export function startSessionCostHydration() {
  let key = null
  let ids = []
  const stopEffect = effect(() => {
    ids = sessionIds(sessionsSignal.value)
    const next = ids.join(',')
    if (next === key) return
    key = next
    hydrateSessionCosts(ids)
  })
  const timer = setInterval(() => hydrateSessionCosts(ids), REFRESH_MS)
  return () => { stopEffect(); clearInterval(timer) }
}
