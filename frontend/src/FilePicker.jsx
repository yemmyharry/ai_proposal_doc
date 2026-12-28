import { useState } from 'react'

export const ACCEPT = '.pdf,.docx,.txt,.md,.csv'
const MB = 1024 * 1024

// Catches the common mistakes before anything is uploaded. The server checks again.
export function checkFiles(files, existing = []) {
  const ok = []
  const problems = []
  let count = existing.length
  let total = existing.reduce((n, m) => n + m.size, 0)
  for (const f of files) {
    const ext = f.name.slice(f.name.lastIndexOf('.')).toLowerCase()
    if (!ACCEPT.split(',').includes(ext)) problems.push(`${f.name} is not a PDF, Word (.docx), text or CSV file.`)
    else if (f.size === 0) problems.push(`${f.name} is empty.`)
    else if (f.size > 5 * MB) problems.push(`${f.name} is larger than 5 MB.`)
    else if (existing.concat(ok).some((o) => o.name === f.name && o.size === f.size)) problems.push(`${f.name} is already added.`)
    else if (count >= 5) problems.push(`${f.name} was left out. The limit is 5 items.`)
    else if (total + f.size > 15 * MB) problems.push(`${f.name} was left out. The limit is 15 MB in total.`)
    else { ok.push(f); count++; total += f.size }
  }
  return { ok, problems }
}

export const fileSize = (n) => (n >= MB ? `${(n / MB).toFixed(1)} MB` : `${Math.max(1, Math.round(n / 1024))} KB`)

export default function FilePicker({ existing, onAdd, disabled }) {
  const [over, setOver] = useState(false)
  const [problems, setProblems] = useState([])
  const take = (list) => {
    const r = checkFiles([...list], existing)
    setProblems(r.problems)
    if (r.ok.length) onAdd(r.ok)
  }
  return (
    <div>
      <label
        className={`drop ${over ? 'over' : ''}`}
        onDragOver={(e) => { e.preventDefault(); setOver(true) }}
        onDragLeave={() => setOver(false)}
        onDrop={(e) => { e.preventDefault(); setOver(false); if (!disabled) take(e.dataTransfer.files) }}
      >
        <span><b>Choose files</b> or drop them here</span>
        <small>PDF, Word (.docx), text or CSV. Up to 5 items, 5 MB each, 15 MB in total.</small>
        <input type="file" multiple accept={ACCEPT} disabled={disabled} onChange={(e) => { take(e.target.files); e.target.value = '' }} />
      </label>
      {problems.length > 0 && <ul className="problems" role="alert">{problems.map((p) => <li key={p}>{p}</li>)}</ul>}
    </div>
  )
}
