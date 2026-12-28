import { createContext, useCallback, useContext, useEffect, useRef, useState } from 'react'
import { useBlocker } from 'react-router-dom'

export const STATUS = {
  draft: 'Draft',
  in_review: 'In review',
  changes_requested: 'Changes requested',
  approved: 'Approved',
  sent: 'Delivered',
}

export const Status = ({ value, archived }) => (
  <span className={`status ${archived ? 'archived' : value}`}>{archived ? 'Archived' : STATUS[value]}</span>
)

export function ErrorNote({ error, onClose }) {
  if (!error) return null
  return (
    <div className="note bad" role="alert">
      <div>
        {error.message}
        {error.requestId && <small>Request ID {error.requestId}. Search for it in the server log.</small>}
      </div>
      {onClose && <button className="link" onClick={onClose}>Dismiss</button>}
    </div>
  )
}

function inline(text) {
  return text.split('**').map((part, i) => {
    const bits = part.split(/(\[\s*to\s+confirm[^\]]*\]?)/i).map((b, j) => (/^\[\s*to\s+confirm/i.test(b) ? <mark key={j}>{b}</mark> : b))
    return i % 2 ? <strong key={i}>{bits}</strong> : <span key={i}>{bits}</span>
  })
}

// Renders the same small markdown subset as the PDF. No HTML is ever injected.
export function Prose({ text }) {
  const out = []
  let list = null
  text.split('\n').forEach((raw, i) => {
    const line = raw.trim()
    const bullet = line.match(/^[-*] (.*)/)
    const num = line.match(/^(\d{1,2})\. +(.*)/)
    if (bullet || num) {
      const type = bullet ? 'ul' : 'ol'
      if (list?.type !== type) {
        list = { type, items: [], key: i, start: num ? Number(num[1]) : undefined }
        out.push(list)
      }
      list.items.push(<li key={i}>{inline(bullet ? bullet[1] : num[2])}</li>)
      return
    }
    if (!line) return
    list = null
    out.push(line.startsWith('#') ? <h4 key={i}>{line.replace(/^#+\s*/, '')}</h4> : <p key={i}>{inline(line)}</p>)
  })
  return (
    <div className="prose">
      {out.map((b) => (b.items ? (b.type === 'ul' ? <ul key={b.key}>{b.items}</ul> : <ol key={b.key} start={b.start}>{b.items}</ol>) : b))}
    </div>
  )
}

export function Dialog({ title, children, onClose, canClose }) {
  const ref = useRef(null)
  useEffect(() => { ref.current.showModal() }, [])
  const mayClose = () => !canClose || canClose()
  return (
    <dialog
      ref={ref}
      aria-label={title}
      onCancel={(e) => { if (e.target === ref.current && !mayClose()) e.preventDefault() }}
      onClose={(e) => e.target === ref.current && onClose()}
    >
      <header>
        <h2>{title}</h2>
        <button type="button" className="link" onClick={() => mayClose() && ref.current.close()}>Close</button>
      </header>
      {children}
    </dialog>
  )
}

const Feedback = createContext(null)
export const useFeedback = () => useContext(Feedback)

// Gives every screen `toast(text)` and `await ask({ title, body, yes, danger })`.
export function FeedbackProvider({ children }) {
  const [message, setMessage] = useState(null)
  const [question, setQuestion] = useState(null)
  const timer = useRef()
  const toast = useCallback((text) => {
    clearTimeout(timer.current)
    setMessage(text)
    timer.current = setTimeout(() => setMessage(null), 4000)
  }, [])
  const ask = useCallback((q) => new Promise((resolve) => setQuestion({ ...q, resolve })), [])
  const answer = (v) => { question.resolve(v); setQuestion(null) }
  const [value] = useState({ toast, ask })
  return (
    <Feedback.Provider value={value}>
      {children}
      <div className="toast" role="status" aria-live="polite">{message && <span>{message}</span>}</div>
      {question && (
        <Dialog title={question.title} onClose={() => answer(false)}>
          <p>{question.body}</p>
          <div className="actions">
            <button className={question.danger ? 'danger' : 'primary'} autoFocus onClick={() => answer(true)}>{question.yes}</button>
            <button onClick={() => answer(false)}>Cancel</button>
          </div>
        </Dialog>
      )}
    </Feedback.Provider>
  )
}

// Warns before the tab closes or reloads while there is unsaved text.
export function useLeaveWarning(active) {
  useEffect(() => {
    if (!active) return
    const stop = (e) => e.preventDefault()
    window.addEventListener('beforeunload', stop)
    return () => window.removeEventListener('beforeunload', stop)
  }, [active])
}

// Asks before a link or the back button leaves a page with unsaved text.
// The router allows one blocker at a time, so use this once per page.
export function useNavigationGuard(active) {
  const { ask } = useFeedback()
  const blocker = useBlocker(({ currentLocation, nextLocation }) => active && currentLocation.pathname !== nextLocation.pathname)
  useEffect(() => {
    if (blocker.state !== 'blocked') return
    ask({ title: 'Leave without saving?', body: 'You have a section open for editing. Unsaved changes will be lost.', yes: 'Leave', danger: true })
      .then((yes) => (yes ? blocker.proceed() : blocker.reset()))
  }, [blocker, ask])
}
