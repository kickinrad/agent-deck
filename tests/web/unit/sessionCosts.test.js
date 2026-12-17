// sessionCosts.js fills sessionCostsSignal from /api/costs/batch so the
// right rail's Usage card shows real costs instead of "not available".
import { describe, it, expect, vi, afterEach } from 'vitest'

const modPath = '../../../internal/web/static/app/sessionCosts.js'
const statePath = '../../../internal/web/static/app/state.js'

const ok = (body) => ({ ok: true, json: async () => body })

describe('session cost hydration', () => {
  afterEach(() => vi.unstubAllGlobals())

  it('lists only session ids from a menu snapshot', async () => {
    const { sessionIds } = await import(modPath)
    expect(sessionIds([
      { type: 'group', group: { path: 'web' } },
      { type: 'session', session: { id: 'a' } },
      { type: 'session', session: {} },
      null,
      { type: 'session', session: { id: 'b' } },
    ])).toEqual(['a', 'b'])
  })

  it('posts the ids and stores the returned costs', async () => {
    const { hydrateSessionCosts } = await import(modPath)
    const { sessionCostsSignal } = await import(statePath)
    const fetchMock = vi.fn().mockResolvedValue(ok({ costs: { a: 1.25 } }))
    vi.stubGlobal('fetch', fetchMock)

    await hydrateSessionCosts(['a', 'b'])

    const [path, init] = fetchMock.mock.calls[0]
    expect(path).toBe('/api/costs/batch')
    expect(init.method).toBe('POST')
    expect(JSON.parse(init.body)).toEqual({ ids: ['a', 'b'] })
    expect(sessionCostsSignal.value).toEqual({ a: 1.25 })
  })

  it('keeps the last known costs when the fetch fails', async () => {
    const { hydrateSessionCosts } = await import(modPath)
    const { sessionCostsSignal } = await import(statePath)
    sessionCostsSignal.value = { a: 2 }
    vi.stubGlobal('fetch', vi.fn().mockRejectedValue(new Error('offline')))

    await hydrateSessionCosts(['a'])

    expect(sessionCostsSignal.value).toEqual({ a: 2 })
  })

  it('refetches when the session set changes, and stops cleanly', async () => {
    const { startSessionCostHydration } = await import(modPath)
    const { sessionsSignal } = await import(statePath)
    const fetchMock = vi.fn().mockResolvedValue(ok({ costs: {} }))
    vi.stubGlobal('fetch', fetchMock)
    sessionsSignal.value = [{ type: 'session', session: { id: 'a' } }]

    const stop = startSessionCostHydration()
    sessionsSignal.value = [{ type: 'session', session: { id: 'a' } }]
    expect(fetchMock).toHaveBeenCalledTimes(1)
    sessionsSignal.value = [{ type: 'session', session: { id: 'a' } }, { type: 'session', session: { id: 'b' } }]
    expect(fetchMock).toHaveBeenCalledTimes(2)
    stop()
    sessionsSignal.value = []
    expect(fetchMock).toHaveBeenCalledTimes(2)
  })
})

describe('right rail events', () => {
  it('picks the events routed to the session, newest first', async () => {
    const { sessionEvents } = await import('../../../internal/web/static/app/RightRail.js')
    const watchers = [
      { name: 'inbox', events: [
        { at: '2026-12-01T09:00:00Z', subject: 'old', sessionId: 's1' },
        { at: '2026-12-01T10:00:00Z', subject: 'other', sessionId: 's2' },
      ] },
      { name: 'gh', events: [{ at: '2026-12-02T09:00:00Z', subject: 'new', sessionId: 's1' }] },
    ]
    expect(sessionEvents(watchers, 's1').map(e => [e.watcher, e.subject])).toEqual([['gh', 'new'], ['inbox', 'old']])
    expect(sessionEvents(undefined, 's1')).toEqual([])
  })
})
