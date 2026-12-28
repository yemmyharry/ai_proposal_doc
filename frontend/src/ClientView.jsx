import { useEffect, useState } from 'react'
import { useParams } from 'react-router-dom'
import { api, longDate } from './api.js'
import { Prose } from './ui.jsx'

export default function ClientView() {
  const { token } = useParams()
  const [p, setP] = useState(null)
  const [error, setError] = useState(null)
  useEffect(() => {
    api('/public/' + token).then((d) => { setP(d); document.title = `Proposal for ${d.company_name}` }, setError)
  }, [token])
  if (error)
    return (
      <main className="gone">
        <h1>{error.status === 404 ? 'This proposal is not available' : 'The proposal could not be loaded'}</h1>
        <p className="muted">{error.status === 404 ? 'It may be being updated. Please contact the person at Koya Talent who sent you the link.' : error.message}</p>
      </main>
    )
  if (!p) return <p className="loading">Loading…</p>
  return (
    <main className="client">
      <a className="button" href={`/api/public/${token}/pdf?download`}>Download PDF</a>
      <article className="paper">
        <Cover p={p} />
        {p.sections.map((s, i) => (
          <section key={s.key}><h3>{i + 1}. {s.title}</h3><Prose text={s.content} /></section>
        ))}
        <Closing name={p.salesperson_name} />
      </article>
      <a className="button primary end" href={`/api/public/${token}/pdf?download`}>Download PDF</a>
    </main>
  )
}

export const Cover = ({ p }) => (
  <header className="cover">
    <p className="from">Koya Talent</p>
    <h1>Proposal for {p.client_name}</h1>
    <p className="company">{p.company_name}</p>
    <p className="muted">Prepared by {p.salesperson_name}{p.date_of_call && <><br />Date: {longDate(p.date_of_call)}</>}</p>
  </header>
)

export const Closing = ({ name }) => (
  <footer className="closing"><p>Looking forward to working together.</p><p>Warm regards,</p><p><strong>{name}</strong><br />Koya Talent</p></footer>
)
