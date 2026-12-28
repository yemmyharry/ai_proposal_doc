export class ApiError extends Error {
  constructor(message, status, requestId) {
    super(message)
    this.status = status
    this.requestId = requestId
  }
}

export async function api(path, { method = 'GET', body } = {}) {
  const form = body instanceof FormData
  let res
  try {
    res = await fetch('/api' + path, {
      method,
      headers: body && !form ? { 'Content-Type': 'application/json' } : undefined,
      body: form ? body : body ? JSON.stringify(body) : undefined,
    })
  } catch {
    throw new ApiError('Could not reach the server. Check your connection and try again.', 0)
  }
  if (res.status === 204) return null
  const data = await res.json().catch(() => null)
  if (!res.ok) {
    if (res.status === 401 && path !== '/login' && path !== '/me') window.dispatchEvent(new Event('signed-out'))
    throw new ApiError(data?.error || `The server returned an error (HTTP ${res.status}).`, res.status, data?.request_id)
  }
  return data
}

export const when = (t) =>
  t ? new Date(t).toLocaleString(undefined, { day: 'numeric', month: 'short', year: 'numeric', hour: '2-digit', minute: '2-digit' }) : '-'

export const longDate = (iso) =>
  iso ? new Date(iso + 'T00:00:00').toLocaleDateString('en-GB', { day: 'numeric', month: 'long', year: 'numeric' }) : ''
