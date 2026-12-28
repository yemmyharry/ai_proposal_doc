import { useEffect, useState } from 'react'
import { api, when } from './api.js'
import { Dialog, ErrorNote, Prose, useFeedback } from './ui.jsx'

const IDEAS = ['Make it shorter', 'Make it more specific to this client', 'Use simpler words']

export default function SectionCard({ n, s, p, canEdit, locked, busy, run, setEditing }) {
  const [mode, setMode] = useState('') // '', edit, regen, history
  const [text, setText] = useState('')
  const [base, setBase] = useState('') // what the section said when editing began
  const [wish, setWish] = useState('')
  const [revs, setRevs] = useState(null)
  const [revError, setRevError] = useState(null)
  const { ask } = useFeedback()
  const isEdit = mode === 'edit'
  const dirty = isEdit && text !== base
  const clash = isEdit && s.content !== base
  const outdated = p.outdated[s.key]
  const path = `/sections/${s.key}`
  const working = busy === 'regen:' + s.key

  useEffect(() => {
    if (!isEdit) return
    setEditing((c) => c + 1)
    return () => setEditing((c) => c - 1)
  }, [isEdit, setEditing])

  const edit = () => { setText(s.content); setBase(s.content); setMode('edit') }
  const save = async (content) => (await run('save:' + s.key, path, { method: 'PUT', body: { version: p.version, content } })) && setMode('')
  const cancel = async () => {
    if (!dirty || (await ask({ title: 'Discard your changes?', body: `Your edits to ${s.title} have not been saved.`, yes: 'Discard', danger: true }))) setMode('')
  }
  const regen = async () => {
    if (await run('regen:' + s.key, path + '/regenerate', { body: { version: p.version, instruction: wish } })) {
      setMode('')
      setWish('')
    }
  }
  const history = () => {
    setMode('history'); setRevs(null); setRevError(null)
    api(`/proposals/${p.id}${path}/revisions`).then(setRevs, setRevError)
  }
  const keys = (e) => {
    if ((e.metaKey || e.ctrlKey) && e.key === 'Enter' && canEdit && !locked && text.trim()) { e.preventDefault(); save(text) }
    if (e.key === 'Escape') cancel()
  }

  return (
    <section id={s.key} className={working ? 'working' : ''}>
      <div className="sec-head">
        <h3>{n}. {s.title}</h3>
        {!mode && canEdit && (
          <div className="tools">
            <button className="link" disabled={locked} onClick={edit}>Edit</button>
            <button className="link" disabled={locked} onClick={() => setMode('regen')}>Regenerate</button>
            <button className="link" onClick={history}>History</button>
          </div>
        )}
      </div>
      {outdated && canEdit && !isEdit && <p className="stale">Changed in the intake since this was written: {outdated.join(', ')}. Edit or regenerate this section.</p>}
      {isEdit ? (
        <div className="editor">
          {!canEdit && <div className="note warn">This proposal is now locked, so you cannot save. Copy your text if you need it.</div>}
          {clash && canEdit && (
            <div className="note warn"><div>
              <strong>{s.updated_by} changed this section while you were editing</strong>
              <p>Saving replaces their version. It stays in the history.</p>
              <details><summary>See their version</summary><Prose text={s.content} /></details>
            </div></div>
          )}
          <textarea aria-label={`Edit ${s.title}`} value={text} maxLength={29000} onChange={(e) => setText(e.target.value)} onKeyDown={keys} autoFocus
            rows={Math.min(24, Math.max(8, text.split('\n').length + Math.ceil(text.length / 90)))} />
          <small>Use “- ” for bullets, “### ” for a subheading and **bold**. Ctrl or ⌘ + Enter saves.</small>
          <div className="actions">
            <button className="primary" disabled={!canEdit || locked || !text.trim() || (!dirty && !clash)} onClick={() => save(text)}>{busy === 'save:' + s.key ? 'Saving…' : 'Save section'}</button>
            <button onClick={cancel}>Cancel</button>
          </div>
        </div>
      ) : <Prose text={s.content} />}
      {mode === 'regen' && canEdit && (
        <div className="editor">
          <label>What should change?<textarea rows={2} value={wish} maxLength={2000} disabled={working} onChange={(e) => setWish(e.target.value)} placeholder="Leave empty for a fresh version" autoFocus /></label>
          <div className="chips">{IDEAS.map((i) => <button key={i} type="button" disabled={working} onClick={() => setWish(wish.trim() ? `${wish.trim()}. ${i}` : i)}>{i}</button>)}</div>
          <div className="actions">
            <button className="primary" disabled={locked} onClick={regen}>{working ? <><span className="spin" /> Rewriting…</> : 'Regenerate this section'}</button>
            <button disabled={working} onClick={() => setMode('')}>Cancel</button>
          </div>
          <small>Only this section changes. The current version stays in its history.</small>
        </div>
      )}
      {mode === 'history' && (
        <Dialog title={`${s.title}: earlier versions`} onClose={() => setMode('')}>
          <ErrorNote error={revError} />
          {!revs && !revError && <p className="loading">Loading…</p>}
          {revs?.map((r, i) => (
            <div key={i} className="rev">
              <div className="sec-head"><small>{r.updated_by}, {when(r.updated_at)}</small>
                {r.content === s.content ? <small>Current</small> : canEdit && <button className="link" disabled={locked} onClick={() => save(r.content)}>Restore</button>}
              </div>
              <Prose text={r.content} />
            </div>
          ))}
        </Dialog>
      )}
    </section>
  )
}
