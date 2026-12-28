package main

import (
	"math"
	"regexp"
	"strconv"
	"strings"
)

// Claude is told to write this marker wherever the inputs leave a hole.
// A proposal containing one cannot be submitted, approved or sent.
//
// placeholderRe also catches the markers people type by hand and template
// variables that were never filled in.
var placeholderRe = regexp.MustCompile(`(?i)\[\s*(?:to\s+confirm|tbc|tbd|insert|add|enter|your|client|company|name|date|price|amount)\b|\{\{|\b(?:TBD|TBC)\b|\blorem ipsum\b|\bX{3,}\b`)

func hasPlaceholder(s string) bool { return placeholderRe.MatchString(s) }

var (
	numberRe = regexp.MustCompile(`(?i)(\d[\d,]*(?:\.\d+)?)\s*(k|m|thousand|million)?\b`)
	figureRe = regexp.MustCompile(`(?i)(?:[$€£₦]|\b(?:USD|EUR|GBP|NGN)\s?)\s?\d[\d,]*(?:\.\d+)?(?:\s?(?:k|m|thousand|million)\b)?|\d+(?:\.\d+)?\s?%`)
)

func parseNumbers(s string) []float64 {
	var out []float64
	for _, m := range numberRe.FindAllStringSubmatch(s, -1) {
		v, err := strconv.ParseFloat(strings.ReplaceAll(m[1], ",", ""), 64)
		if err != nil {
			continue
		}
		switch strings.ToLower(m[2]) {
		case "k", "thousand":
			v *= 1e3
		case "m", "million":
			v *= 1e6
		}
		out = append(out, v)
	}
	return out
}

type figureWarning struct {
	Section string `json:"section"`
	Figure  string `json:"figure"`
	// NotesOnly means the figure is in the supporting material but not in the
	// intake, so it may be internal, such as a discount floor.
	NotesOnly bool `json:"notes_only"`
}

func contains(known []float64, v float64) bool {
	for _, k := range known {
		if math.Abs(k-v) < 0.005 {
			return true
		}
	}
	return false
}

// unsupportedFigures lists money amounts and percentages in the proposal that a
// person should check, because the intake does not contain them. PDFs are not searched.
func unsupportedFigures(p *Proposal) []figureWarning {
	var src, notes strings.Builder
	for _, f := range intakeFields {
		src.WriteString(*f.Value(&p.Intake) + "\n")
	}
	for _, m := range p.Materials {
		notes.WriteString(m.Text + "\n")
	}
	inIntake, inNotes := parseNumbers(src.String()), parseNumbers(notes.String())
	out := []figureWarning{}
	seen := map[figureWarning]bool{}
	for _, s := range p.Sections {
		for _, fig := range figureRe.FindAllString(s.Content, -1) {
			nums := parseNumbers(fig)
			if len(nums) == 0 || contains(inIntake, nums[0]) {
				continue
			}
			fromNotes := contains(inNotes, nums[0])
			if fromNotes && strings.HasSuffix(fig, "%") {
				continue // percentages from notes are usually facts about the client
			}
			w := figureWarning{s.Key, strings.TrimSpace(fig), fromNotes}
			if !seen[w] {
				seen[w] = true
				out = append(out, w)
			}
		}
	}
	return out
}

// blockers lists what must be fixed before a proposal can go to review.
func blockers(p *Proposal) []string {
	out := []string{}
	if len(p.Sections) == 0 {
		return append(out, "Generate the proposal first.")
	}
	for _, d := range sectionDefs {
		s := p.section(d.Key)
		if s == nil || strings.TrimSpace(s.Content) == "" {
			out = append(out, d.Title+" is empty.")
		} else if hasPlaceholder(s.Content) {
			out = append(out, d.Title+" still has a placeholder, such as “TO CONFIRM” or “TBD”.")
		} else if bad := unprintable(s.Content); bad != "" {
			out = append(out, d.Title+" has characters the PDF cannot show: "+bad)
		}
	}
	if bad := unprintable(p.Intake.ClientName + p.Intake.CompanyName + p.Intake.SalespersonName); bad != "" {
		out = append(out, "The names in the intake have characters the PDF cannot show: "+bad)
	}
	if !validEmail(p.Intake.ClientEmail) {
		out = append(out, "Client email is missing.")
	}
	return out
}

// enforceBlankFields is the backstop for the prompt: if pricing or timeline was
// left blank and there is no supporting material it could have come from, the
// section must carry a marker even if Claude forgot to add one.
func enforceBlankFields(p *Proposal, sections map[string]string) {
	if len(p.Materials) > 0 {
		return
	}
	for _, f := range []struct{ value, key, note string }{
		{p.Intake.EstimatedPricing, "pricing", "[TO CONFIRM: pricing was not provided in the intake]"},
		{p.Intake.ProposedTimeline, "timeline", "[TO CONFIRM: timeline was not provided in the intake]"},
	} {
		if c, ok := sections[f.key]; ok && f.value == "" && !hasPlaceholder(c) {
			sections[f.key] = f.note + "\n\n" + c
		}
	}
}
