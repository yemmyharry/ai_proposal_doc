import { useEffect, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { api } from './api.js'
import FilePicker, { fileSize } from './FilePicker.jsx'
import IntakeForm, { EMPTY } from './IntakeForm.jsx'
import { ErrorNote, useFeedback } from './ui.jsx'

// The form is kept in this tab until it is submitted, so a reload loses nothing.
const KEY = 'koya-new-proposal'
const restore = () => { try { return JSON.parse(sessionStorage.getItem(KEY)) } catch { return null } }

export default function NewProposal({ me }) {
  const [saved] = useState(restore)
  const [intake, setIntake] = useState({ ...EMPTY, salesperson_name: me.user.name, ...saved?.intake })
  const [notes, setNotes] = useState(saved?.notes || '')
  const [files, setFiles] = useState([])
  const [error, setError] = useState(null)
  const [busy, setBusy] = useState(false)
  const go = useNavigate()
  const { ask } = useFeedback()

  useEffect(() => {
    try { sessionStorage.setItem(KEY, JSON.stringify({ intake, notes })) } catch { /* storage is full or off */ }
  }, [intake, notes])

  if (me.user.role !== 'salesperson') return <main className="page"><h1>New proposal</h1><p>Sign in as a salesperson to create one.</p></main>

  async function clear() {
    if (!(await ask({ title: 'Clear the form?', body: 'Everything you typed here will be removed.', yes: 'Clear form', danger: true }))) return
    setIntake({ ...EMPTY, salesperson_name: me.user.name })
    setNotes('')
    setFiles([])
  }

  async function submit(e) {
    e.preventDefault()
    setBusy(true)
    setError(null)
    const body = new FormData()
    body.append('intake', JSON.stringify(intake))
    body.append('notes', notes)
    files.forEach((f) => body.append('files', f))
    try {
      const p = await api('/proposals', { method: 'POST', body })
      sessionStorage.removeItem(KEY)
      go(`/proposals/${p.id}`, { state: { generate: true }, replace: true })
    } catch (err) {
      setError(err)
      setBusy(false)
      window.scrollTo({ top: 0 })
    }
  }

  const blank = ['project_scope', 'goals_and_objectives', 'recommended_services', 'proposed_timeline', 'estimated_pricing'].filter((k) => !intake[k].trim()).length

  return (
    <main className="page narrow">
      <header className="head">
        <h1>New proposal</h1>
        <button type="button" className="link" onClick={clear}>Clear form</button>
      </header>
      <p className="muted">Leave a field empty if the call did not cover it. The draft will mark the gap instead of guessing.</p>
      <ErrorNote error={error} />
      <form onSubmit={submit}>
        <IntakeForm value={intake} onChange={setIntake} />
        <fieldset className="group">
          <legend>Supporting material</legend>
          <label className="wide">
            <span>Notes or transcript<em> optional</em></span>
            <textarea rows={5} value={notes} onChange={(e) => setNotes(e.target.value)} />
          </label>
          <div className="wide">
            <FilePicker existing={notes.trim() ? [...files, { name: '', size: notes.length }] : files} onAdd={(f) => setFiles([...files, ...f])} disabled={busy} />
            <ul className="files">
              {files.map((f, i) => (
                <li key={i}><span>{f.name} <small>{fileSize(f.size)}</small></span><button type="button" className="link" aria-label={`Remove ${f.name}`} onClick={() => setFiles(files.filter((x) => x !== f))}>Remove</button></li>
              ))}
            </ul>
          </div>
        </fieldset>
        <div className="submitbar">
          <span className="muted">{blank ? `${blank} of 5 project fields still empty` : 'All project fields filled in'}</span>
          <button className="primary" disabled={busy}>{busy ? 'Saving…' : 'Save and generate proposal'}</button>
        </div>
      </form>
    </main>
  )
}
