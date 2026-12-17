// panes/usePolledJSON.js -- Poll a read-only JSON endpoint while a component
// is mounted. Returns { data, error }: data keeps the last good response, so
// a failed tick shows the error without blanking what was already on screen.
// The interval is cleared on unmount.
import { useEffect, useState } from 'preact/hooks'
import { apiFetch } from '../api.js'

export function usePolledJSON(path, intervalMs) {
  const [state, setState] = useState({ data: null, error: null })
  useEffect(() => {
    let live = true
    const load = () => apiFetch('GET', path, undefined, { quiet: true })
      .then(data => { if (live) setState({ data, error: null }) })
      .catch(err => { if (live) setState(prev => ({ data: prev.data, error: err.message })) })
    load()
    const timer = setInterval(load, intervalMs)
    return () => { live = false; clearInterval(timer) }
  }, [path, intervalMs])
  return state
}
