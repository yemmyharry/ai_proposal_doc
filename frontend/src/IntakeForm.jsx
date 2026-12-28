export const EMPTY = {
  client_name: '', client_email: '', company_name: '', date_of_call: '', salesperson_name: '', client_needs_summary: '',
  project_scope: '', goals_and_objectives: '', recommended_services: '', proposed_timeline: '', estimated_pricing: '',
}

const FIELDS = [
  ['The client', [
    ['client_name', 'Client name', { required: true }],
    ['company_name', 'Company name', { required: true }],
    ['client_email', 'Client email', { type: 'email', hint: 'Needed before approval' }],
    ['date_of_call', 'Date of call', { type: 'date' }],
    ['salesperson_name', 'Salesperson name', { required: true }],
  ]],
  ['The call', [
    ['client_needs_summary', "Summary of client's needs", { rows: 4, required: true, hint: 'The problem the client wants to solve' }],
    ['project_scope', 'Project scope', { rows: 4, hint: 'What the client wants built or delivered' }],
    ['goals_and_objectives', 'Goals and objectives', { rows: 3, hint: 'Outcomes such as growth, efficiency or less manual work' }],
  ]],
  ['The offer', [
    ['recommended_services', 'Recommended services or deliverables', { rows: 3 }],
    ['proposed_timeline', 'Proposed timeline', { rows: 2, hint: 'Duration, phases or delivery window' }],
    ['estimated_pricing', 'Estimated pricing', { rows: 2, hint: 'Price, range or pricing notes' }],
  ]],
]

export default function IntakeForm({ value, onChange }) {
  return FIELDS.map(([title, fields]) => (
    <fieldset key={title} className="group">
      <legend>{title}</legend>
      {fields.map(([k, label, { rows, hint, type = 'text', required }]) => {
        const props = { value: value[k], required, onChange: (e) => onChange({ ...value, [k]: e.target.value }), maxLength: 9000 }
        return (
          <label key={k} className={rows ? 'wide' : ''}>
            <span>{label}{!required && <em> optional</em>}</span>
            {rows ? <textarea rows={rows} {...props} /> : <input type={type} {...props} />}
            {hint && <small>{hint}</small>}
          </label>
        )
      })}
    </fieldset>
  ))
}
