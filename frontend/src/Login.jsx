import { useEffect, useState } from 'react'
import { Link } from 'react-router-dom'
import { api } from './api.js'
import { ErrorNote } from './ui.jsx'

const ROLES = [['salesperson', 'Salesperson', 'Writes and sends'], ['approver', 'Approver', 'Reviews and approves']]
const TITLES = { in: 'Sign in to Koya Proposals', up: 'Create your account', forgot: 'Reset your password' }

function useSubmit(path, onDone) {
  const [error, setError] = useState(null)
  const [busy, setBusy] = useState(false)
  const submit = (body) => {
    setBusy(true)
    setError(null)
    return api(path, { method: 'POST', body }).then(onDone, setError).finally(() => setBusy(false))
  }
  return { error, busy, submit }
}

// With `as`, this signs the same person back in after their session ended.
export function SignIn({ as, onDone }) {
  const [email, setEmail] = useState(as?.email || '')
  const [password, setPassword] = useState('')
  const { error, busy, submit } = useSubmit('/login', onDone)
  return (
    <form onSubmit={(e) => { e.preventDefault(); submit({ email, password }) }} className="stack">
      <ErrorNote error={error} />
      <label>Email<input type="email" value={email} readOnly={!!as} onChange={(e) => setEmail(e.target.value)} autoComplete="username" required /></label>
      <label>Password<input type="password" value={password} onChange={(e) => setPassword(e.target.value)} autoComplete="current-password" required /></label>
      <button className="primary" disabled={busy}>{busy ? 'Signing in…' : 'Sign in'}</button>
    </form>
  )
}

function SignUp({ open, onDone }) {
  const [form, setForm] = useState({ name: '', email: '', password: '', role: 'salesperson', code: '' })
  const { error, busy, submit } = useSubmit('/signup', onDone)
  const set = (k) => (e) => setForm({ ...form, [k]: e.target.value })
  return (
    <form onSubmit={(e) => { e.preventDefault(); submit(form) }} className="stack">
      <ErrorNote error={error} />
      <label>Your name<input value={form.name} onChange={set('name')} autoComplete="name" required maxLength={80} /></label>
      <label>Email<input type="email" value={form.email} onChange={set('email')} autoComplete="username" required /></label>
      <label>Password<input type="password" value={form.password} onChange={set('password')} autoComplete="new-password" required minLength={8} /><small>At least 8 characters</small></label>
      <fieldset className="roles">
        <legend>Role</legend>
        {ROLES.map(([v, l, d]) => (
          <label key={v} className={form.role === v ? 'on' : ''}>
            <input type="radio" name="role" value={v} checked={form.role === v} onChange={set('role')} />
            <span>{l}<small>{d}</small></span>
          </label>
        ))}
      </fieldset>
      {!open && <label>Invite code<input type="password" value={form.code} onChange={set('code')} autoComplete="off" required /><small>Ask your team for the code for this role</small></label>}
      <button className="primary" disabled={busy}>{busy ? 'Creating…' : 'Create account'}</button>
      <small>Nobody can approve their own proposal. To try both roles, create a second account with another email.</small>
    </form>
  )
}

function Forgot() {
  const [email, setEmail] = useState('')
  const [sent, setSent] = useState(false)
  const { error, busy, submit } = useSubmit('/forgot', () => setSent(true))
  if (sent) return <p role="status">If {email} has an account, a reset link is on its way. It works for one hour. Check your spam folder too.</p>
  return (
    <form onSubmit={(e) => { e.preventDefault(); submit({ email }) }} className="stack">
      <ErrorNote error={error} />
      <label>Email<input type="email" value={email} onChange={(e) => setEmail(e.target.value)} autoComplete="username" required /></label>
      <button className="primary" disabled={busy}>{busy ? 'Sending…' : 'Send reset link'}</button>
    </form>
  )
}

export default function Account({ onDone }) {
  const [mode, setMode] = useState('in')
  const [info, setInfo] = useState({ open: false, can_reset: false })
  useEffect(() => { api('/signup').then(setInfo, () => {}) }, [])
  const to = (m, text) => <button type="button" className="link" onClick={() => setMode(m)}>{text}</button>
  return (
    <section className="card signin">
      <h2>{TITLES[mode]}</h2>
      {mode === 'in' && <SignIn onDone={onDone} />}
      {mode === 'up' && <SignUp open={info.open} onDone={onDone} />}
      {mode === 'forgot' && <Forgot />}
      <div className="switch">
        {mode === 'in' ? <>{to('up', 'Create an account')}{info.can_reset && to('forgot', 'Forgot your password?')}</> : to('in', 'Back to sign in')}
      </div>
    </section>
  )
}

export function Reset() {
  const [token] = useState(() => window.location.hash.slice(1))
  const [password, setPassword] = useState('')
  const [done, setDone] = useState(false)
  const { error, busy, submit } = useSubmit('/reset', () => setDone(true))
  return (
    <main className="page narrow">
      <section className="card signin">
        <h1>Choose a new password</h1>
        {done ? <><p role="status">Your password is changed, and you are signed in.</p><Link className="button primary" to="/">Go to proposals</Link></> : (
          <form onSubmit={(e) => { e.preventDefault(); submit({ token, password }) }} className="stack">
            <ErrorNote error={error} />
            <label>New password<input type="password" value={password} onChange={(e) => setPassword(e.target.value)} autoComplete="new-password" required minLength={8} /><small>At least 8 characters</small></label>
            <button className="primary" disabled={busy}>{busy ? 'Saving…' : 'Save password'}</button>
          </form>
        )}
      </section>
    </main>
  )
}
