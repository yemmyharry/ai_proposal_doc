import { useCallback, useEffect, useRef, useState } from 'react'
import { useLocation, useNavigate, useParams } from 'react-router-dom'
import { api, when } from './api.js'
import { Closing, Cover } from './ClientView.jsx'
import { eventLabel } from './events.js'
import FilePicker from './FilePicker.jsx'
import IntakeForm from './IntakeForm.jsx'
import NextStep, { Figures } from './NextStep.jsx'
import SectionCard from './SectionCard.jsx'
import { Dialog, ErrorNote, Status, useFeedback, useLeaveWarning, useNavigationGuard } from './ui.jsx'

const DONE = {
  generate: 'Draft ready', submit: 'Submitted for approval', approve: 'Approved', changes: 'Changes requested', reopen: 'Reopened for editing',
  send: 'Email sent', mark: 'Marked as delivered', intake: 'Intake saved', material: 'Supporting material updated', link: 'Client link updated', email: 'Client email saved', hand: 'Draft started from the template', archive: 'Done',
}

export default function Workspace({ me }) {
  const { id } = useParams()
  // The key resets all local state when a copy opens at a new address.
  return <Proposal key={id} id={id} me={me} />
}

function Proposal({ id, me }) {
  const loc = useLocation()
  const go = useNavigate()
  const { toast, ask } = useFeedback()
  const [p, setP] = useState(null)
  const [error, setError] = useState(null)
  const [busy, setBusy] = useState('') // what is running, '' when idle
  const [showIntake, setShowIntake] = useState(false)
  const [editing, setEditing] = useState(0) // open section editors
  const started = useRef(false)
  const running = useRef(false)
  const sales = me.user.role === 'salesperson'
  useLeaveWarning(editing > 0)
  useNavigationGuard(editing > 0)

  const load = useCallback(() => api('/proposals/' + id).then((d) => { if (!running.current) setP(d) }), [id])

  // Runs one change. After a failure the proposal is reloaded, because the
  // server records failures and moves the version on.
  const run = useCallback(async (label, path, opts) => {
    if (running.current) return false
    running.current = true
    setBusy(label)
    setError(null)
    try {
      setP(await api(`/proposals/${id}${path}`, { method: 'POST', ...opts }))
      toast(DONE[label] || 'Section saved')
      return true
    } catch (e) {
      setError(e)
      const fresh = await api('/proposals/' + id).catch(() => null)
      if (fresh) setP(fresh)
      return false
    } finally {
      running.current = false
      setBusy('')
    }
  }, [id, toast])

  useEffect(() => { load().catch(setError) }, [load])

  useEffect(() => {
    if (p && loc.state?.generate && !started.current) {
      started.current = true
      go(loc.pathname, { replace: true, state: null })
      if (!p.sections.length) run('generate', '/generate')
    }
  }, [p, loc, go, run])

  // Stay current with what other people do: quickly while Claude or an email is
  // running, slowly otherwise, and whenever the tab comes back into view.
  const waiting = p && !busy && (p.generating || p.sending)
  const loaded = !!p
  useEffect(() => {
    if (!loaded || busy) return
    const refresh = () => { if (!document.hidden) load().catch(() => {}) }
    const t = setInterval(refresh, waiting ? 3000 : 20000)
    window.addEventListener('focus', refresh)
    return () => { clearInterval(t); window.removeEventListener('focus', refresh) }
  }, [loaded, busy, waiting, load])

  if (!p) return <main className="page"><ErrorNote error={error} />{!error && <p className="loading">Loading…</p>}</main>

  const v = { version: p.version }
  const open = ['draft', 'changes_requested'].includes(p.status) && !p.archived
  const locked = !!busy || p.generating || p.sending
  const canEdit = sales && open
  const drafted = p.sections.length > 0
  const writing = busy === 'generate' || (p.generating && !busy)
  const words = p.sections.reduce((n, s) => n + s.content.split(/\s+/).filter(Boolean).length, 0)

  async function regenerateAll() {
    if (await ask({ title: 'Rewrite every section?', body: 'Claude will write a new draft from the current inputs. Your edits stay in each section’s history.', yes: 'Rewrite proposal' }))
      run('generate', '/generate', { body: v })
  }
  async function duplicate() {
    setBusy('duplicate')
    try {
      const copy = await api(`/proposals/${id}/duplicate`, { method: 'POST' })
      toast(`${copy.ref} created as a copy`)
      go('/proposals/' + copy.id)
    } catch (e) {
      setError(e)
      setBusy('')
    }
  }
  async function archive() {
    const on = !p.archived
    if (on && !(await ask({ title: 'Archive this proposal?', body: p.client_link ? 'It leaves the main list, and the client link stops working. You can restore it later.' : 'It leaves the main list. You can restore it later.', yes: 'Archive', danger: true }))) return
    run('archive', '/archive', { body: { ...v, archived: on } })
  }

  return (
    <main className="workspace">
      <header className="head">
        <div><p className="muted">{p.ref}, for {p.intake.client_name}</p><h1>{p.intake.company_name}</h1></div>
        {p.archived ? <Status archived /> : <Steps status={p.status} />}
      </header>

      <div className="next-slot">
        <NextStep key={p.status} {...{ p, sales, locked, busy, run, me, editing }} />
        {open && drafted && <Checks p={p} />}
      </div>

      <div className="doc">
        <ErrorNote error={error} onClose={() => setError(null)} />
        {!error && p.last_error && !writing && <ErrorNote error={{ message: p.last_error }} />}
        {!me.claude_ready && canEdit && <div className="note warn">Claude is not connected. Set ANTHROPIC_API_KEY on the server.</div>}
        {p.archived && <div className="note warn"><div>This proposal is archived, so nothing can be changed or sent.</div>{sales && <button className="link" disabled={locked} onClick={archive}>Restore</button>}</div>}
        {p.status === 'changes_requested' && <div className="note warn"><div><strong>Changes requested</strong><p className="pre">{p.review_note}</p></div></div>}
        {writing && <Writing />}

        {drafted ? (
          <>
            <nav className="toc" aria-label="Sections">
              {p.sections.map((s) => <a key={s.key} href={'#' + s.key} className={p.outdated[s.key] ? 'flag' : ''}>{s.title}</a>)}
              <small>{words} words</small>
            </nav>
            <article className="paper" aria-busy={writing}>
              <Cover p={p.intake} />
              {p.sections.map((s, i) => (
                <SectionCard key={s.key} n={i + 1} s={s} p={p} canEdit={canEdit} locked={locked} busy={busy} run={run} setEditing={setEditing} />
              ))}
              <Closing name={p.intake.salesperson_name} />
            </article>
          </>
        ) : writing ? (
          <div className="paper skeleton" aria-hidden="true">{[45, 30, 0, 95, 88, 60, 0, 92, 80, 96, 40].map((w, i) => <i key={i} data-w={w} />)}</div>
        ) : (
          <div className="empty">
            <h2>No draft yet</h2>
            {canEdit && (
              <>
                <button className="primary" disabled={locked} onClick={() => run('generate', '/generate', { body: v })}>Generate proposal</button>
                <button className="link" disabled={locked} onClick={() => run('hand', '/by-hand', { body: v })}>Write it by hand from the template</button>
              </>
            )}
          </div>
        )}
      </div>

      <aside>
        <section className="card">
          <h2>Inputs</h2>
          <button className="link" onClick={() => setShowIntake(true)}>{canEdit ? 'View or edit intake' : 'View intake'}</button>
          <Materials p={p} canEdit={canEdit} locked={locked} run={run} />
          {canEdit && drafted && (
            <>
              <button disabled={locked || editing > 0} onClick={regenerateAll}>Regenerate whole proposal</button>
              {editing > 0 && <small>Save or cancel your open edits first.</small>}
            </>
          )}
        </section>
        <section className="card">
          <h2>History</h2>
          <History events={p.events} />
        </section>
        {sales && (
          <section className="card plainlinks">
            <button className="link" disabled={locked || editing > 0} onClick={duplicate}>Make a copy as a new draft</button>
            <button className="link" disabled={locked || editing > 0} onClick={archive}>{p.archived ? 'Restore from archive' : 'Archive'}</button>
          </section>
        )}
      </aside>

      {showIntake && <IntakeDialog p={p} canEdit={canEdit && (!locked || busy === 'intake')} busy={busy === 'intake'} run={run} error={error} onClose={() => setShowIntake(false)} />}
    </main>
  )
}

function Steps({ status }) {
  const at = { draft: 0, changes_requested: 0, in_review: 1, approved: 2, sent: 4 }[status]
  return (
    <ol className="steps" aria-label="Progress">
      {[status === 'changes_requested' ? 'Revise' : 'Draft', 'Approval', 'Send', 'Delivered'].map((l, i) => (
        <li key={l} className={i < at ? 'done' : i === at ? 'now' : ''} aria-current={i === at ? 'step' : undefined}>{l}</li>
      ))}
    </ol>
  )
}

function Writing() {
  const [secs, setSecs] = useState(0)
  useEffect(() => {
    const t = setInterval(() => setSecs((s) => s + 1), 1000)
    return () => clearInterval(t)
  }, [])
  return (
    <div className="note info"><span className="spin" />
      <div><span role="status">Claude is writing the proposal.</span> <span className="num">{secs}s</span>
        <small>{secs < 90 ? 'You can leave this page. The draft will be here when you come back.' : 'This is taking longer than usual. It stops by itself after five minutes if Claude does not answer.'}</small>
      </div>
    </div>
  )
}

function Checks({ p }) {
  const outdated = p.sections.filter((s) => p.outdated[s.key])
  if (!p.gaps.length && !p.unsupported_figures.length && !p.blank_fields.length && !p.material_used.length && !outdated.length) return null
  const title = (key) => p.sections.find((s) => s.key === key)?.title
  return (
    <section className="card">
      <h2>Check before you submit</h2>
      {outdated.length > 0 && <div className="note warn"><div><strong>The intake changed after the draft</strong><ul>{outdated.map((s) => <li key={s.key}><a href={'#' + s.key}>{s.title}</a> may be out of date</li>)}</ul></div></div>}
      {p.gaps.length > 0 && <><h3>Questions from Claude</h3><ul>{p.gaps.map((g, i) => <li key={i}>{g.question} <a href={'#' + g.section}>{title(g.section)}</a></li>)}</ul></>}
      <Figures p={p} />
      {p.blank_fields.length > 0 && <><h3>Left blank in the intake</h3><p>{p.blank_fields.map((f) => f.label).join(', ')}</p></>}
      {p.material_used.length > 0 && <details><summary>What Claude used from your material</summary><ul>{p.material_used.map((m, i) => <li key={i}>{m}</li>)}</ul></details>}
    </section>
  )
}

function History({ events }) {
  const [all, setAll] = useState(false)
  return (
    <>
      <ol className="history">
        {(all ? events : events.slice(0, 5)).map((e) => (
          <li key={e.id} className={e.outcome}>
            <strong>{eventLabel(e)}</strong>
            <small>{e.actor}, {when(e.created_at)}</small>
            {e.detail && <p>{e.detail}</p>}
          </li>
        ))}
      </ol>
      {events.length > 5 && <button className="link" onClick={() => setAll(!all)}>{all ? 'Show less' : `Show all ${events.length}`}</button>}
    </>
  )
}

function Materials({ p, canEdit, locked, run }) {
  const [notes, setNotes] = useState('')
  const { ask } = useFeedback()
  const upload = async (files, text) => {
    const body = new FormData()
    files.forEach((f) => body.append('files', f))
    if (text) body.append('notes', text)
    if ((await run('material', '/materials', { body })) && text) setNotes('')
  }
  const remove = async (m) => {
    if (await ask({ title: 'Remove this material?', body: `${m.name} will be deleted from this proposal. The draft does not change.`, yes: 'Remove', danger: true }))
      run('material', `/materials/${m.id}`, { method: 'DELETE' })
  }
  return (
    <>
      <h3>Supporting material</h3>
      {p.materials.length === 0 && <p className="muted">None</p>}
      <ul className="files">
        {p.materials.map((m) => (
          <li key={m.id}><span>{m.name}</span>{canEdit && <button className="link" disabled={locked} aria-label={`Remove ${m.name}`} onClick={() => remove(m)}>Remove</button>}</li>
        ))}
      </ul>
      {canEdit && (
        <details><summary>Add material</summary>
          <FilePicker existing={p.materials} disabled={locked} onAdd={(f) => upload(f)} />
          <label>Or paste notes<textarea rows={3} value={notes} onChange={(e) => setNotes(e.target.value)} /></label>
          <button disabled={locked || !notes.trim()} onClick={() => upload([], notes)}>Add notes</button>
          <small>New material is used the next time you regenerate.</small>
        </details>
      )}
    </>
  )
}

function IntakeDialog({ p, canEdit, busy, run, error, onClose }) {
  const [intake, setIntake] = useState(p.intake)
  const [base] = useState(p.intake)
  const dirty = Object.keys(base).some((k) => base[k] !== intake[k])
  useLeaveWarning(dirty)
  async function save(e) {
    e.preventDefault()
    if (await run('intake', '/intake', { method: 'PUT', body: { version: p.version, intake } })) onClose()
  }
  return (
    <Dialog title="Intake" onClose={onClose} canClose={() => !dirty || window.confirm('Close without saving your changes?')}>
      <ErrorNote error={error} />
      <form onSubmit={save}>
        <fieldset disabled={!canEdit} className="plain"><IntakeForm value={intake} onChange={setIntake} /></fieldset>
        {canEdit && <div className="actions"><button className="primary" disabled={busy || !dirty}>{busy ? 'Saving…' : 'Save intake'}</button><small>The draft does not change by itself. Sections that may be out of date will be marked.</small></div>}
      </form>
    </Dialog>
  )
}
