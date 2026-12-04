import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import App from './App'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  vi.unstubAllEnvs()
  vi.restoreAllMocks()
})

describe('App', () => {
  it('fetches a greeting and shows the message and count', async () => {
    vi.stubEnv('VITE_API_BASE_URL', '/api')
    const fetchMock = vi.fn().mockResolvedValue(
      new Response(JSON.stringify({ message: 'Hello, world!', count: 1 }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      }),
    )
    vi.stubGlobal('fetch', fetchMock)

    render(<App />)
    fireEvent.click(screen.getByRole('button', { name: '问候' }))

    await waitFor(() => expect(screen.getByText('Hello, world!')).toBeTruthy())
    expect(screen.getByText('调用次数：1')).toBeTruthy()
    expect(fetchMock).toHaveBeenCalledWith('/api/v1/greeter/world')
  })

  it('shows an error when the response is not OK', async () => {
    vi.stubEnv('VITE_API_BASE_URL', '/api')
    const fetchMock = vi.fn().mockResolvedValue(new Response('failed', { status: 500 }))
    vi.stubGlobal('fetch', fetchMock)

    render(<App />)
    fireEvent.click(screen.getByRole('button', { name: '问候' }))

    await waitFor(() => expect(screen.getByText('请求失败：HTTP 500')).toBeTruthy())
  })
})
