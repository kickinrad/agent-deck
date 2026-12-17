// setTheme is the one place a theme choice is applied: it persists the id
// and sets data-theme (design-tokens.css theme blocks) plus the .dark class
// the Tailwind dark variant reads.
import { describe, it, expect, beforeEach } from 'vitest'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'

const statePath = '../../../internal/web/static/app/state.js'

describe('setTheme', () => {
  beforeEach(() => {
    document.documentElement.removeAttribute('data-theme')
    document.documentElement.classList.remove('dark')
  })

  it('applies and stores Tokyo Mono Night as a dark theme', async () => {
    const { setTheme, themeSignal } = await import(statePath)
    setTheme('tokyo-mono')
    expect(themeSignal.value).toBe('tokyo-mono')
    expect(document.documentElement.dataset.theme).toBe('tokyo-mono')
    expect(document.documentElement.classList.contains('dark')).toBe(true)
    expect(localStorage.getItem('theme')).toBe('tokyo-mono')
  })

  it('applies Tokyo Mono Day as a light theme', async () => {
    const { setTheme } = await import(statePath)
    document.documentElement.classList.add('dark')
    setTheme('tokyo-mono-day')
    expect(document.documentElement.dataset.theme).toBe('tokyo-mono-day')
    expect(document.documentElement.classList.contains('dark')).toBe(false)
  })

  it('ignores an unknown theme id', async () => {
    const { setTheme, themeSignal } = await import(statePath)
    setTheme('tokyo-mono')
    setTheme('neon')
    expect(themeSignal.value).toBe('tokyo-mono')
    expect(document.documentElement.dataset.theme).toBe('tokyo-mono')
    expect(localStorage.getItem('theme')).toBe('tokyo-mono')
  })

  it('offers a design-tokens.css block for every non-default theme', async () => {
    const { THEMES } = await import(statePath)
    const css = readFileSync(resolve(import.meta.dirname, '../../../internal/web/static/app/design-tokens.css'), 'utf8')
    for (const t of THEMES.filter(t => t.id !== 'dark')) {
      expect(css, t.id).toContain(`:root[data-theme="${t.id}"]`)
    }
  })
})
