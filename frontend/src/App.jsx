import { useEffect, useState } from 'react'
import { Link, NavLink, Route, Routes, useNavigate } from 'react-router-dom'
import { api, when } from './api.js'
import ClientView from './ClientView.jsx'
import { eventLabel } from './events.js'
import LoginForm from './Login.jsx'
import NewProposal from './NewProposal.jsx'
import { Dialog, ErrorNote, FeedbackProvider, Status } from './ui.jsx'
import Workspace from './Workspace.jsx'

export default function App() {
  return (
    <Routes>
      <Route path="/p/:token" element={<ClientView />} />
      <Route path="*" element={<FeedbackProvider><Internal /></FeedbackProvider>} />
    </Routes>
  )
}

function Internal() {
  const [me, setMe] = useState(undefined)
  const [expired, setExpired] = useState(false)
  const [error, setError] = useState(null)
  const load = () =>
    api('/me').then((d) => { setError(null); setMe(d); setExpired(false) }, (e) => { if (e.status === 401) setMe(null); else setError(e) })
  useEffect(() => {
    load()
    // Keep the page on screen, so text being typed survives an expired session.
    const out = () => setExpired(true)
    window.addEventListener('signed-out', out)
    return () => window.removeEventListener('signed-out', out)
  }, [])

  if (error) return <main className="page"><ErrorNote error={error} /><button onClick={load}>Try again</button></main>
  if (me === undefined) return <p className="loading">Loading…</p>
  if (me === null)
    return (
      <main className="login">
        <section className="pitch">
          <img src="/icon.svg" alt="" width="44" />
          <h1>From discovery call to approved proposal</h1>
          <ol>
            <li>Enter what the client told you.</li>
            <li>Claude drafts it and marks what is missing.</li>
            <li>You revise it, and an approver signs it off.</li>
            <li>Only then can the client see it.</li>
          </ol>
        </section>
        <section className="card signin"><h2>Sign in to Koya Proposals</h2><LoginForm onDone={load} /></section>
      </main>
    )
  const sales = me.user.role === 'salesperson'
  return (
    <>
      <nav className="bar">
        <Link to="/" className="brand"><img src="/icon.svg" alt="" /> Koya Proposals</Link>
        <NavLink to="/" end>Proposals</NavLink>
        <NavLink to="/log">Log</NavLink>
        <span className="who">{me.user.name}, {me.user.role}</span>
        <button className="link" onClick={() => api('/logout', { method: 'POST' }).then(() => setMe(null), setError)}>Sign out</button>
      </nav>
      <Routes>
        <Route path="/" element={<List sales={sales} />} />
        <Route path="/new" element={<NewProposal me={me} />} />
        <Route path="/log" element={<Log />} />
        <Route path="/proposals/:id" element={<Workspace me={me} />} />
        <Route path="*" element={<main className="page"><h1>Page not found</h1><Link to="/">Back to proposals</Link></main>} />
      </Routes>
      {expired && (
        <Dialog title="Your session ended" onClose={load} canClose={() => window.confirm('Leave this page? Unsaved text will be lost.')}>
          <p>Sign in again to carry on. Anything you typed is still on the page.</p>
          <LoginForm as={me.user} onDone={load} />
        </Dialog>
      )}
    </>
  )
}

function useFetch(path) {
  const [state, setState] = useState({})
  useEffect(() => {
    let live = true
    const get = () => api(path).then((data) => live && setState({ data }), (error) => live && setState((s) => ({ ...s, error })))
    get()
    window.addEventListener('focus', get)
    return () => { live = false; window.removeEventListener('focus', get) }
  }, [path])
  return state
}

const FILTERS = [
  ['open', 'Active', (p) => !p.archived],
  ['writing', 'To finish', (p) => !p.archived && ['draft', 'changes_requested'].includes(p.status)],
  ['in_review', 'Waiting for approval', (p) => !p.archived && p.status === 'in_review'],
  ['approved', 'Ready to send', (p) => !p.archived && p.status === 'approved'],
  ['sent', 'Delivered', (p) => !p.archived && p.status === 'sent'],
  ['archived', 'Archived', (p) => p.archived],
]

function List({ sales }) {
  const { data, error } = useFetch('/proposals')
  const go = useNavigate()
  const [filter, setFilter] = useState(sales ? 'open' : 'in_review')
  const [q, setQ] = useState('')
  const all = data || []
  const match = FILTERS.find((f) => f[0] === filter)[2]
  const words = q.toLowerCase().split(/\s+/).filter(Boolean)
  const rows = all.filter((p) => {
    const text = [p.ref, p.intake.company_name, p.intake.client_name, p.intake.salesperson_name].join(' ').toLowerCase()
    return match(p) && words.every((w) => text.includes(w))
  })
  return (
    <main className="page">
      <header className="head">
        <h1>Proposals</h1>
        {sales && <button className="primary" onClick={() => go('/new')}>New proposal</button>}
      </header>
      <ErrorNote error={error} />
      {!data && !error && <p className="loading">Loading…</p>}
      {data && all.length === 0 && (
        <div className="empty">
          <h2>No proposals yet</h2>
          <p className="muted">{sales ? 'Start with the notes from your last discovery call.' : 'Proposals appear here when a salesperson submits them.'}</p>
          {sales && <Link className="button primary" to="/new">Create the first one</Link>}
        </div>
      )}
      {all.length > 0 && (
        <>
          <div className="toolbar">
            <div className="tabs" role="group" aria-label="Filter proposals">
              {FILTERS.map(([k, l, fn]) => (
                <button key={k} aria-pressed={filter === k} onClick={() => setFilter(k)}>{l} <span>{all.filter(fn).length}</span></button>
              ))}
            </div>
            <input type="search" aria-label="Search proposals" placeholder="Search company, client or reference" value={q} onChange={(e) => setQ(e.target.value)} />
          </div>
          {rows.length === 0 ? (
            <div className="empty"><p>{q ? `Nothing here matches “${q}”.` : 'Nothing here right now.'}</p></div>
          ) : (
            <ul className="rows">
              {rows.map((p) => (
                <li key={p.id}>
                  <Link to={`/proposals/${p.id}`}>
                    <span className="main"><b>{p.intake.company_name}</b><small>{p.ref}, for {p.intake.client_name}</small></span>
                    <span className="owner">{p.intake.salesperson_name}<small>Updated {when(p.updated_at)}</small></span>
                    <span className="state"><Status value={p.status} archived={p.archived} />{p.last_error && <small className="badtext">Last action failed</small>}</span>
                  </Link>
                </li>
              ))}
            </ul>
          )}
        </>
      )}
    </main>
  )
}

function Log() {
  const { data, error } = useFetch('/log')
  const [failed, setFailed] = useState(false)
  const rows = (data || []).filter((e) => !failed || e.outcome === 'failed')
  return (
    <main className="page">
      <header className="head">
        <h1>Log</h1>
        <a className="button" href="/api/log.csv">Download proposals (CSV)</a>
      </header>
      <p className="muted">Every action on every proposal, newest first. Failures keep their cause and a request ID.</p>
      <ErrorNote error={error} />
      <label className="check"><input type="checkbox" checked={failed} onChange={(e) => setFailed(e.target.checked)} /> Failures only</label>
      {data && rows.length === 0 && <div className="empty"><p>{failed ? 'No failures logged.' : 'Nothing logged yet.'}</p></div>}
      {rows.length > 0 && (
        <div className="scroll">
          <table>
            <thead><tr><th>When</th><th>Proposal</th><th>Action</th><th>By</th><th>Detail</th></tr></thead>
            <tbody>
              {rows.map((e) => (
                <tr key={e.id} className={e.outcome}>
                  <td className="nowrap">{when(e.created_at)}</td>
                  <td>{e.proposal_id ? <Link to={`/proposals/${e.proposal_id}`}>{e.company}</Link> : '-'}<small>{e.ref}</small></td>
                  <td>{eventLabel(e)}</td>
                  <td>{e.actor}<small>{e.role}</small></td>
                  <td className="detail">{e.detail}{e.outcome === 'failed' && <small>Request ID {e.request_id}</small>}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </main>
  )
}
