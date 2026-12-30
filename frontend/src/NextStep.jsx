import { useState } from 'react'
import { when } from './api.js'
import { useFeedback } from './ui.jsx'

export function Figures({ p }) {
  if (!p.unsupported_figures.length) return null
  const title = (key) => p.sections.find((s) => s.key === key)?.title
  const list = (only) => p.unsupported_figures.filter((f) => f.notes_only === only)
  const block = (heading, items) => items.length > 0 && (
    <><strong>{heading}</strong><ul>{items.map((f) => <li key={f.section + f.figure}>{f.figure} in <a href={'#' + f.section}>{title(f.section)}</a></li>)}</ul></>
  )
  return (
    <div className="note warn"><div>
      {block('Figures not in the intake or notes', list(false))}
      {block('Figures found only in the notes. Should the client see them?', list(true))}
      {p.has_unsearched_pdf && <small>An attached PDF could not be searched, so check it yourself.</small>}
    </div></div>
  )
}

const same = (a, b) => a.trim().toLowerCase() === b.trim().toLowerCase()

// The address can change until the proposal is sent. It is not part of the approved text.
function Recipient({ p, locked, busy, act }) {
  const now = p.intake.client_email
  const [email, setEmail] = useState(null) // null while not editing
  if (email === null)
    return <div className="recipient"><span>Client email: <b>{now || 'none'}</b></span><button className="link" disabled={locked} onClick={() => setEmail(now)}>{now ? 'Change' : 'Add'}</button></div>
  return (
    <form className="stack" onSubmit={async (e) => { e.preventDefault(); if (await act('email', '/client-email', { email })) setEmail(null) }}>
      <label>Client email<input type="email" autoFocus required value={email} onChange={(e) => setEmail(e.target.value)} /></label>
      <div className="actions">
        <button disabled={locked || email.trim() === now}>{busy === 'email' ? 'Saving…' : 'Save email'}</button>
        <button type="button" className="link" onClick={() => setEmail(null)}>Cancel</button>
      </div>
    </form>
  )
}

// The one card that says what happens now, for this person and this status.
export default function NextStep({ p, sales, locked, busy, run, me, editing }) {
  const [note, setNote] = useState('')
  const [copied, setCopied] = useState(false)
  const { ask } = useFeedback()
  if (p.archived || !p.sections.length) return null

  const act = (label, path, extra) => run(label, path, { method: label === 'email' ? 'PUT' : 'POST', body: { version: p.version, ...extra } })
  const recipient = sales && <Recipient {...{ p, locked, busy, act }} />
  const pdf = <a className="button" href={`/api/proposals/${p.id}/pdf`} target="_blank" rel="noreferrer">Open PDF</a>
  const reopen = (
    <button className="link" disabled={locked} onClick={async () => (await ask({ title: 'Reopen for editing?', body: 'It will need approval again, and the client link stops working until then.', yes: 'Reopen' })) && act('reopen', '/reopen')}>
      Reopen for editing
    </button>
  )
  const link = p.client_link && (
    <>
      <div className="copy">
        <input readOnly value={p.client_link} aria-label="Client link" disabled={p.link_disabled} onFocus={(e) => e.target.select()} />
        <button disabled={p.link_disabled} onClick={() => navigator.clipboard.writeText(p.client_link).then(() => setCopied(true), () => {})}>{copied ? 'Copied' : 'Copy'}</button>
      </div>
      {p.link_disabled && <small className="badtext">This link is off. The client cannot open it.</small>}
      {sales && (
        <button className="link" disabled={locked} onClick={async () => (p.link_disabled || (await ask({ title: 'Turn off the client link?', body: 'Anyone who has the link will see that the proposal is not available. A PDF that was already emailed cannot be recalled.', yes: 'Turn off link', danger: true }))) && act('link', '/link', { disabled: !p.link_disabled })}>
          {p.link_disabled ? 'Turn the link back on' : 'Turn off this link'}
        </button>
      )}
    </>
  )

  if (p.status === 'in_review') {
    const own = p.submitted_by_id ? p.submitted_by_id === me.user.id : same(p.submitted_by, me.user.name)
    return (
      <section className="card next">
        <h2>{sales ? 'Waiting for approval' : 'Your decision'}</h2>
        <p>Submitted by {p.submitted_by}. The text is locked, and the client cannot see it.</p>
        {!sales && Object.keys(p.outdated).length > 0 && <p className="note warn">The intake changed after some sections were written: {p.sections.filter((s) => p.outdated[s.key]).map((s) => s.title).join(', ')}.</p>}
        {!sales && <Figures p={p} />}
        {recipient}
        {pdf}
        {sales ? reopen : (
          <>
            {own && <p className="note warn">You submitted this, so someone else has to approve it.</p>}
            <label>Note<textarea rows={3} value={note} maxLength={4000} onChange={(e) => setNote(e.target.value)} placeholder="Required if you request changes" /></label>
            <button className="primary" disabled={locked || own} onClick={() => act('approve', '/approve', { note })}>{busy === 'approve' ? 'Approving…' : 'Approve'}</button>
            <button disabled={locked || !note.trim()} onClick={() => act('changes', '/request-changes', { note })}>Request changes</button>
          </>
        )}
      </section>
    )
  }
  if (p.status === 'approved')
    return (
      <section className="card next">
        <h2>{sales ? 'Ready to send' : 'Approved'}</h2>
        <p>Approved by {p.approved_by}, {when(p.approved_at)}.{p.review_note && ` “${p.review_note}”`}</p>
        {recipient}
        {pdf}
        {sales && (
          <>
            <details><summary>Preview the email</summary>
              <div className="mail"><p><b>To</b> {p.email_preview.to}</p><p><b>Subject</b> {p.email_preview.subject}</p><pre>{p.email_preview.text}</pre></div>
            </details>
            {!me.email_ready && <p className="note warn">Email is not set up on the server. Share the link yourself instead.</p>}
            <button className="primary" disabled={locked || !me.email_ready || p.link_disabled}
              onClick={async () => (await ask({ title: 'Send this proposal?', body: `${p.intake.client_name} will get the link and the PDF at ${p.email_preview.to}. An email cannot be taken back.`, yes: 'Send email' })) && act('send', '/send')}>
              {busy === 'send' || p.sending ? 'Sending…' : `Email to ${p.intake.client_name}`}
            </button>
            <details open={!me.email_ready}><summary>Share it another way</summary>
              {link}
              <label>How did the client receive it?<input value={note} maxLength={500} onChange={(e) => setNote(e.target.value)} placeholder="Shared the link on WhatsApp" /></label>
              <button disabled={locked || !note.trim()} onClick={() => act('mark', '/mark-delivered', { note })}>Mark as delivered</button>
            </details>
            {reopen}
          </>
        )}
      </section>
    )
  if (p.status === 'sent')
    return (
      <section className="card next">
        <h2>Delivered</h2>
        <p>{p.delivered_via === 'email' ? `Emailed to ${p.intake.client_email}` : p.delivery_ref}, {when(p.delivered_at)}. Approved by {p.approved_by}.</p>
        {link}{pdf}
        {sales && <small>Need to change something? Make a copy as a new draft.</small>}
      </section>
    )
  return (
    <section className="card next">
      <h2>{sales ? 'Submit for approval' : 'Not submitted yet'}</h2>
      {sales ? (
        <>
          {p.blockers.length > 0 ? <><p>Fix these first:</p><ul>{p.blockers.map((b) => <li key={b}>{b}</li>)}</ul></> : <p>Read it through, then send it to an approver.</p>}
          {recipient}
          {pdf}
          <button className="primary" disabled={locked || p.blockers.length > 0 || editing > 0} onClick={() => act('submit', '/submit')}>{busy === 'submit' ? 'Submitting…' : 'Submit for approval'}</button>
          {editing > 0 && <small>Save or cancel your open edits first.</small>}
        </>
      ) : <p>The salesperson is still working on this.</p>}
    </section>
  )
}
