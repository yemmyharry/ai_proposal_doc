const LABELS = {
  created: ['Created', 'Create'],
  intake_updated: ['Intake updated', 'Intake update'],
  material_added: ['Material added', 'Material upload'],
  material_removed: ['Material removed', 'Material removal'],
  generated: ['Proposal generated', 'Generation'],
  section_regenerated: ['Section regenerated', 'Section regeneration'],
  section_edited: ['Section edited', 'Section edit'],
  started_by_hand: ['Started by hand', 'Starting by hand'],
  client_email_changed: ['Client email changed', 'Client email change'],
  submitted: ['Submitted for approval', 'Submission'],
  approved: ['Approved', 'Approval'],
  changes_requested: ['Changes requested', 'Change request'],
  reopened: ['Reopened', 'Reopening'],
  sent: ['Delivered', 'Delivery'],
  archived: ['Archived', 'Archiving'],
  restored: ['Restored', 'Restoring'],
  link_disabled: ['Client link turned off', 'Turning the link off'],
  link_enabled: ['Client link turned on', 'Turning the link on'],
  permission_denied: ['', 'Permission check'],
  pdf_preview: ['', 'PDF preview'],
}

export function eventLabel(e) {
  const l = LABELS[e.type] || [e.type, e.type]
  return e.outcome === 'failed' ? `${l[1]} failed` : l[0]
}
