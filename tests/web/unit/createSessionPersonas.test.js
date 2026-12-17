// The persona bar in the create-session dialog: GET /api/personas lists the
// persona folders, and one click fills the name and working dir so Create is
// the only other click. Tool and model stay selectable.
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, waitFor } from '@testing-library/preact'
import { html } from 'htm/preact'

const apiPath = '../../../internal/web/static/app/api.js'
const statePath = '../../../internal/web/static/app/state.js'

vi.mock('../../../internal/web/static/app/api.js', () => ({
  apiFetch: vi.fn(),
  authHeaders: () => ({}),
}))

const PERSONAS = [
  { name: 'bob', path: '/home/me/.personas/bob' },
  { name: 'piper', path: '/home/me/.personas/piper' },
]

describe('create-session persona bar', () => {
  beforeEach(async () => {
    const state = await import(statePath)
    state.mutationsEnabledSignal.value = true
    state.pickerToolsSignal.value = []
    state.modelCatalogSignal.value = {}
    state.createSessionDialogSignal.value = { groupPath: '', groupName: '', defaultPath: '', tool: '', modelId: '' }
    const { apiFetch } = await import(apiPath)
    apiFetch.mockReset()
    apiFetch.mockImplementation(async (method, path) => {
      if (method === 'GET' && path === '/api/personas') return { personas: PERSONAS }
      if (method === 'GET' && path.startsWith('/api/session-directory')) return { missing: [] }
      return { sessionId: 'new-id' }
    })
  })

  it('fills name and folder from a persona and creates it with the chosen tool', async () => {
    const { apiFetch } = await import(apiPath)
    const { CreateSessionDialog } = await import('../../../internal/web/static/app/CreateSessionDialog.js')
    const { container, getByText } = render(html`<${CreateSessionDialog}/>`)

    await waitFor(() => expect(container.querySelector('[data-testid="create-session-personas"]')).not.toBeNull())
    fireEvent.click(getByText('piper'))

    const nameInput = container.querySelector('input[placeholder="session-name"]')
    expect(nameInput.value).toBe('piper')
    expect(getByText('piper').className).toContain('on')

    const gemini = [...container.querySelectorAll('.seg-btn')].find(b => b.textContent === 'gemini')
    fireEvent.click(gemini)
    fireEvent.submit(container.querySelector('form'))

    await waitFor(() => expect(apiFetch).toHaveBeenCalledWith('POST', '/api/sessions', expect.objectContaining({
      title: 'piper', projectPath: '/home/me/.personas/piper', tool: 'gemini',
    })))
  })

  it('hides the bar when there are no personas', async () => {
    const { apiFetch } = await import(apiPath)
    apiFetch.mockImplementation(async () => ({ personas: [] }))
    const { CreateSessionDialog } = await import('../../../internal/web/static/app/CreateSessionDialog.js')
    const { container } = render(html`<${CreateSessionDialog}/>`)
    await waitFor(() => expect(apiFetch).toHaveBeenCalledWith('GET', '/api/personas', undefined, { quiet: true }))
    expect(container.querySelector('[data-testid="create-session-personas"]')).toBeNull()
  })
})
