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

const PAGE = 50
const usd = (n) => `$${n.toFixed(2)}`
const FILTERS = [
  ['open', 'Active'],
  ['writing', 'To finish'],
  ['in_review', 'Waiting for approval'],
  ['approved', 'Ready to send'],
  ['sent', 'Delivered'],
  ['archived', 'Archived'],
]

function More({ data, limit, onMore }) {
  if (!data?.more) return null
  if (limit >= 1000) return <p className="muted">Only the newest 1,000 are shown. Search or filter to narrow it down.</p>
  return <p><button onClick={onMore}>Show more</button></p>
}

function List({ sales }) {
  const go = useNavigate()
  const [filter, setFilter] = useState(sales ? 'open' : 'in_review')
  const [q, setQ] = useState('')
  const [search, setSearch] = useState('')
  const [limit, setLimit] = useState(PAGE)
  // Search on the server, once typing pauses.
  useEffect(() => {
    const t = setTimeout(() => { setSearch(q.trim()); setLimit(PAGE) }, 250)
    return () => clearTimeout(t)
  }, [q])
  const { data, error } = useFetch('/proposals?' + new URLSearchParams({ tab: filter, q: search, limit }))
  const counts = data?.counts || {}
  const rows = data?.items || []
  const total = (counts.open || 0) + (counts.archived || 0)
  return (
    <main className="page">
      <header className="head">
        <h1>Proposals</h1>
        {sales && <button className="primary" onClick={() => go('/new')}>New proposal</button>}
      </header>
      <ErrorNote error={error} />
      {!data && !error && <p className="loading">Loading…</p>}
      {data && total === 0 && (
        <div className="empty">
          <h2>No proposals yet</h2>
          <p className="muted">{sales ? 'Start with the notes from your last discovery call.' : 'Proposals appear here when a salesperson submits them.'}</p>
          {sales && <Link className="button primary" to="/new">Create the first one</Link>}
        </div>
      )}
      {total > 0 && (
        <>
          <div className="toolbar">
            <div className="tabs" role="group" aria-label="Filter proposals">
              {FILTERS.map(([k, l]) => (
                <button key={k} aria-pressed={filter === k} onClick={() => { setFilter(k); setLimit(PAGE) }}>{l} <span>{counts[k]}</span></button>
              ))}
            </div>
            <input type="search" aria-label="Search proposals" maxLength="100" placeholder="Search company, client or reference" value={q} onChange={(e) => setQ(e.target.value)} />
          </div>
          {rows.length === 0 ? (
            <div className="empty"><p>{search ? `Nothing here matches “${search}”.` : 'Nothing here right now.'}</p></div>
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
          <More data={data} limit={limit} onMore={() => setLimit(limit + PAGE)} />
        </>
      )}
    </main>
  )
}

function Log() {
  const [failed, setFailed] = useState(false)
  const [limit, setLimit] = useState(PAGE)
  const { data, error } = useFetch(`/log?limit=${limit}${failed ? '&failed' : ''}`)
  const { data: use } = useFetch('/usage')
  const rows = data?.items || []
  return (
    <main className="page">
      <header className="head">
        <h1>Log</h1>
        <a className="button" href="/api/log.csv">Download proposals (CSV)</a>
      </header>
      <p className="muted">Every action on every proposal, newest first. Failures keep their cause and a request ID.</p>
      <ErrorNote error={error} />
      {use && (
        <p className="usage">
          <b>Claude cost:</b> about {usd(use.day.cost_usd)} of the {usd(use.budget_usd)} limit in the last 24 hours, and {usd(use.month.cost_usd)} in 30 days ({use.month.calls} {use.month.calls === 1 ? 'request' : 'requests'}).
        </p>
      )}
      <label className="check"><input type="checkbox" checked={failed} onChange={(e) => { setFailed(e.target.checked); setLimit(PAGE) }} /> Failures only</label>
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
      <More data={data} limit={limit} onMore={() => setLimit(limit + PAGE)} />
    </main>
  )
}
