import { useState } from 'react'
import { api } from './api.js'
import { ErrorNote } from './ui.jsx'

const ROLES = [['salesperson', 'Salesperson', 'Writes and sends'], ['approver', 'Approver', 'Reviews and approves']]

// With `as`, this signs the same person back in after their session ended.
export default function LoginForm({ as, onDone }) {
  const [form, setForm] = useState({ name: as?.name || '', role: as?.role || 'salesperson', code: '' })
  const [error, setError] = useState(null)
  const [busy, setBusy] = useState(false)
  const set = (k) => (e) => setForm({ ...form, [k]: e.target.value })
  async function submit(e) {
    e.preventDefault()
    setBusy(true)
    setError(null)
    try {
      await api('/login', { method: 'POST', body: form })
      onDone()
    } catch (err) {
      setError(err)
      setBusy(false)
    }
  }
  return (
    <form onSubmit={submit} className="stack">
      <ErrorNote error={error} />
      {!as && (
        <>
          <label>Your name<input value={form.name} onChange={set('name')} autoComplete="name" required maxLength={80} /></label>
          <fieldset className="roles">
            <legend>Role</legend>
            {ROLES.map(([v, l, d]) => (
              <label key={v} className={form.role === v ? 'on' : ''}>
                <input type="radio" name="role" value={v} checked={form.role === v} onChange={set('role')} />
                <span>{l}<small>{d}</small></span>
              </label>
            ))}
          </fieldset>
        </>
      )}
      <label>Access code{as && ` for ${as.name}, ${as.role}`}<input type="password" value={form.code} onChange={set('code')} autoComplete="current-password" required /></label>
      <button className="primary" disabled={busy}>{busy ? 'Signing in…' : 'Sign in'}</button>
    </form>
  )
}
