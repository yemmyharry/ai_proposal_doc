package main

import (
	"fmt"
	"net/mail"
	"strings"
	"time"
)

const (
	statusDraft    = "draft"
	statusInReview = "in_review"
	statusChanges  = "changes_requested"
	statusApproved = "approved"
	statusSent     = "sent"
)

// Intake mirrors assets/intake-form-fields.md, using its suggested keys.
type Intake struct {
	ClientName          string `json:"client_name"`
	ClientEmail         string `json:"client_email"`
	CompanyName         string `json:"company_name"`
	DateOfCall          string `json:"date_of_call"`
	SalespersonName     string `json:"salesperson_name"`
	ClientNeedsSummary  string `json:"client_needs_summary"`
	ProjectScope        string `json:"project_scope"`
	GoalsAndObjectives  string `json:"goals_and_objectives"`
	RecommendedServices string `json:"recommended_services"`
	ProposedTimeline    string `json:"proposed_timeline"`
	EstimatedPricing    string `json:"estimated_pricing"`
}

type intakeField struct {
	Key, Label string
	Required   bool // needed before anything can be generated
	Value      func(*Intake) *string
}

var intakeFields = []intakeField{
	{"client_name", "Client name", true, func(i *Intake) *string { return &i.ClientName }},
	{"client_email", "Client email", false, func(i *Intake) *string { return &i.ClientEmail }},
	{"company_name", "Company name", true, func(i *Intake) *string { return &i.CompanyName }},
	{"date_of_call", "Date of call", false, func(i *Intake) *string { return &i.DateOfCall }},
	{"salesperson_name", "Salesperson name", true, func(i *Intake) *string { return &i.SalespersonName }},
	{"client_needs_summary", "Summary of client's needs", true, func(i *Intake) *string { return &i.ClientNeedsSummary }},
	{"project_scope", "Project scope", false, func(i *Intake) *string { return &i.ProjectScope }},
	{"goals_and_objectives", "Goals and objectives", false, func(i *Intake) *string { return &i.GoalsAndObjectives }},
	{"recommended_services", "Recommended services or deliverables", false, func(i *Intake) *string { return &i.RecommendedServices }},
	{"proposed_timeline", "Proposed timeline", false, func(i *Intake) *string { return &i.ProposedTimeline }},
	{"estimated_pricing", "Estimated pricing", false, func(i *Intake) *string { return &i.EstimatedPricing }},
}

const maxFieldLen = 10000

func (i *Intake) normalize() {
	for _, f := range intakeFields {
		p := f.Value(i)
		*p = strings.TrimSpace(strings.ReplaceAll(*p, "\r\n", "\n"))
	}
}

func (i *Intake) validate() error {
	var missing []string
	for _, f := range intakeFields {
		v := *f.Value(i)
		if f.Required && v == "" {
			missing = append(missing, f.Label)
		}
		if len(v) > maxFieldLen {
			return badRequest("%s is longer than %d characters.", f.Label, maxFieldLen)
		}
	}
	if len(missing) > 0 {
		return badRequest("Fill in these fields first: %s.", strings.Join(missing, ", "))
	}
	if i.ClientEmail != "" && !validEmail(i.ClientEmail) {
		return badRequest("Client email %q is not a valid address.", i.ClientEmail)
	}
	if i.DateOfCall != "" {
		if _, err := time.Parse("2006-01-02", i.DateOfCall); err != nil {
			return badRequest("Date of call must be a real date (YYYY-MM-DD).")
		}
		// One day of slack, because the client may be in a later time zone.
		if i.DateOfCall > time.Now().UTC().AddDate(0, 0, 1).Format("2006-01-02") {
			return badRequest("Date of call is in the future.")
		}
	}
	return nil
}

func (i *Intake) blankFields() []intakeField {
	var out []intakeField
	for _, f := range intakeFields {
		if *f.Value(i) == "" {
			out = append(out, f)
		}
	}
	return out
}

func validEmail(s string) bool {
	a, err := mail.ParseAddress(s)
	return err == nil && a.Address == s && strings.Contains(s[strings.LastIndex(s, "@"):], ".")
}

type sectionDef struct {
	Key, Title string
}

// sectionDefs follows the order and headings of assets/proposal-template.md.
var sectionDefs = []sectionDef{
	{"introduction", "Introduction"},
	{"proposed_solution", "Proposed Solution"},
	{"deliverables", "Deliverables"},
	{"timeline", "Timeline"},
	{"pricing", "Pricing"},
	{"next_steps", "Next Steps"},
}

// templateSections fills assets/proposal-template.md from the intake. Whatever the
// intake does not say is marked, so it cannot be submitted by accident.
func templateSections(in Intake) map[string]string {
	or := func(v, what string) string {
		if v == "" {
			return "[TO CONFIRM: " + what + "]"
		}
		return v
	}
	return map[string]string{
		"introduction":      "Thank you for taking the time to speak with us. Based on our conversation, we have put together this proposal to help " + in.CompanyName + " with the following:\n\n" + in.ClientNeedsSummary + "\n\nThis work supports these goals:\n\n" + or(in.GoalsAndObjectives, "goals and objectives"),
		"proposed_solution": "### Project Scope\n\n" + or(in.ProjectScope, "project scope") + "\n\n### Recommended Approach\n\n[TO CONFIRM: recommended approach]",
		"deliverables":      "You can expect the following key deliverables:\n\n" + or(in.RecommendedServices, "deliverables"),
		"timeline":          "We estimate this project can be completed within:\n\n" + or(in.ProposedTimeline, "timeline"),
		"pricing":           "The estimated cost for this engagement is:\n\n" + or(in.EstimatedPricing, "pricing") + "\n\nIf your needs change during the project, we will work with you to adjust the scope and pricing.",
		"next_steps":        "If you are happy with this proposal, we will send over an agreement to formalize the engagement and start the project. You can reach us with any questions.",
	}
}

func sectionTitle(key string) (string, bool) {
	for _, d := range sectionDefs {
		if d.Key == key {
			return d.Title, true
		}
	}
	return "", false
}

// fieldSections says which sections an intake field feeds. When the field
// changes after drafting, those sections may still state the old facts.
var fieldSections = map[string][]string{
	"client_needs_summary": {"introduction"},
	"goals_and_objectives": {"introduction", "proposed_solution"},
	"project_scope":        {"proposed_solution", "deliverables"},
	"recommended_services": {"proposed_solution", "deliverables"},
	"proposed_timeline":    {"timeline"},
	"estimated_pricing":    {"pricing"},
	"client_name":          {"introduction"},
	"company_name":         {"introduction"},
}

type Section struct {
	Key       string    `json:"key"`
	Title     string    `json:"title"`
	Content   string    `json:"content"`
	Source    string    `json:"source"` // ai | edited
	UpdatedBy string    `json:"updated_by"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Gap is a question Claude raised about something the inputs did not say.
type Gap struct {
	Section  string `json:"section"`
	Question string `json:"question"`
}

type Material struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
	Size int    `json:"size"`
	Text string `json:"-"`
	Data []byte `json:"-"`
}

type Event struct {
	ID         int64     `json:"id"`
	ProposalID *string   `json:"proposal_id"`
	Ref        string    `json:"ref"`
	Company    string    `json:"company"`
	Type       string    `json:"type"`
	Outcome    string    `json:"outcome"`
	Actor      string    `json:"actor"`
	Role       string    `json:"role"`
	Detail     string    `json:"detail"`
	RequestID  string    `json:"request_id"`
	CreatedAt  time.Time `json:"created_at"`
}

type Proposal struct {
	ID            string     `json:"id"`
	Number        int64      `json:"-"`
	Ref           string     `json:"ref"`
	ShareToken    string     `json:"-"`
	Status        string     `json:"status"`
	Version       int        `json:"version"`
	Intake        Intake     `json:"intake"`
	Gaps          []Gap      `json:"gaps"`
	MaterialUsed  []string   `json:"material_used"`
	Model         string     `json:"model"`
	CreatedBy     string     `json:"created_by"`
	SubmittedBy   string     `json:"submitted_by"`
	SubmittedByID string     `json:"submitted_by_id"`
	ApprovedBy    string     `json:"approved_by"`
	ApprovedAt    *time.Time `json:"approved_at"`
	ReviewNote    string     `json:"review_note"`
	DeliveredAt   *time.Time `json:"delivered_at"`
	DeliveredVia  string     `json:"delivered_via"`
	DeliveryRef   string     `json:"delivery_ref"`
	LastError     string     `json:"last_error"`
	// Outdated maps a section to the intake fields changed since it was written.
	Outdated     map[string][]string `json:"outdated"`
	Archived     bool                `json:"archived"`
	LinkDisabled bool                `json:"link_disabled"`
	GeneratingAt *time.Time          `json:"-"`
	SendingAt    *time.Time          `json:"-"`
	CreatedAt    time.Time           `json:"created_at"`
	UpdatedAt    time.Time           `json:"updated_at"`
	Sections     []Section           `json:"sections"`
	Materials    []Material          `json:"materials"`
}

func (p *Proposal) section(key string) *Section {
	for i := range p.Sections {
		if p.Sections[i].Key == key {
			return &p.Sections[i]
		}
	}
	return nil
}

func (p *Proposal) editable() bool { return p.Status == statusDraft || p.Status == statusChanges }

// A claim older than its window belongs to a process that died mid-call.
const (
	generateWindow = 6 * time.Minute
	sendWindow     = 10 * time.Minute
)

func (p *Proposal) generating() bool {
	return p.GeneratingAt != nil && time.Since(*p.GeneratingAt) < generateWindow
}
func (p *Proposal) sending() bool {
	return p.SendingAt != nil && time.Since(*p.SendingAt) < sendWindow
}

// interrupted explains a claim whose process died before it could report back.
func (p *Proposal) interrupted() string {
	switch {
	case p.GeneratingAt != nil && !p.generating():
		return "Writing was interrupted, probably by a server restart. Nothing was lost. Try again."
	case p.SendingAt != nil && !p.sending():
		return "Sending was interrupted, so the email may or may not have gone out. Check the Brevo log before you send it again."
	}
	return ""
}

func (p *Proposal) markOutdated(field intakeField) {
	for _, key := range fieldSections[field.Key] {
		if p.section(key) == nil {
			continue
		}
		known := false
		for _, l := range p.Outdated[key] {
			known = known || l == field.Label
		}
		if !known {
			p.Outdated[key] = append(p.Outdated[key], field.Label)
		}
	}
}

func (p *Proposal) requireEditable() error {
	if p.generating() {
		return conflict("Claude is still writing this proposal. Wait for it to finish.")
	}
	if !p.editable() {
		return conflict("This proposal is locked because its status is %q. Reopen it to make changes.", strings.ReplaceAll(p.Status, "_", " "))
	}
	return nil
}

func proposalRef(n int64) string { return fmt.Sprintf("KT-%04d", n) }
