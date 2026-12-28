package main

import (
	"bytes"
	"embed"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/go-pdf/fpdf"
	"golang.org/x/image/font/sfnt"
)

//go:embed fonts/*.ttf
var fontFS embed.FS

var (
	unsafeName = regexp.MustCompile(`[^A-Za-z0-9]+`)
	numbered   = regexp.MustCompile(`^(\d{1,2})\.\s+(.*)$`)
)

func pdfName(p *Proposal) string {
	c := strings.Trim(unsafeName.ReplaceAllString(p.Intake.CompanyName, "-"), "-")
	if c == "" {
		c = "Client"
	}
	return fmt.Sprintf("Proposal-%s-%s.pdf", c, p.Ref)
}

func longDate(iso string) string {
	t, err := time.Parse("2006-01-02", iso)
	if err != nil {
		return iso
	}
	return t.Format("2 January 2006")
}

var pdfFont = sync.OnceValues(func() (*sfnt.Font, error) {
	b, err := fontFS.ReadFile("fonts/DejaVuSansCondensed.ttf")
	if err != nil {
		return nil, err
	}
	return sfnt.Parse(b)
})

// unprintable returns up to five characters the PDF would drop or garble, so
// they are caught before approval. Right-to-left scripts have glyphs, but the
// PDF library does not lay them out correctly.
func unprintable(s string) string {
	f, err := pdfFont()
	if err != nil {
		return ""
	}
	var buf sfnt.Buffer
	var out []string
	seen := map[rune]bool{}
	for _, r := range s {
		if seen[r] || unicode.IsSpace(r) || r == 0xFE0F || r == 0x200D {
			continue
		}
		seen[r] = true
		g, err := f.GlyphIndex(&buf, r)
		if err != nil || g == 0 || r > 0xFFFF || unicode.In(r, unicode.Arabic, unicode.Hebrew) {
			if out = append(out, string(r)); len(out) == 5 {
				break
			}
		}
	}
	return strings.Join(out, " ")
}

// The PDF library indexes glyphs by 16-bit code point.
func bmp(s string) string {
	return strings.Map(func(r rune) rune {
		if r > 0xFFFF || (r < 0x20 && r != '\n') {
			return -1
		}
		return r
	}, s)
}

const lineH = 5.8

func renderPDF(p *Proposal, draft bool) (out []byte, err error) {
	defer func() {
		if r := recover(); r != nil {
			out, err = nil, fmt.Errorf("PDF renderer crashed: %v", r)
		}
	}()
	pdf := fpdf.New("P", "mm", "A4", "")
	for style, file := range map[string]string{"": "", "B": "-Bold", "I": "-Oblique", "BI": "-BoldOblique"} {
		b, err := fontFS.ReadFile("fonts/DejaVuSansCondensed" + file + ".ttf")
		if err != nil {
			return nil, err
		}
		pdf.AddUTF8FontFromBytes("body", style, b)
	}
	in := p.Intake
	pdf.SetTitle("Proposal for "+bmp(in.CompanyName), true)
	pdf.SetAuthor("Koya Talent", true)
	pdf.SetMargins(24, 24, 24)
	pdf.SetAutoPageBreak(true, 24)
	pdf.AliasNbPages("")
	pdf.SetHeaderFunc(func() {
		if draft {
			pdf.SetFont("body", "B", 8)
			pdf.SetTextColor(180, 60, 30)
			pdf.SetXY(24, 10)
			pdf.CellFormat(162, 5, "DRAFT - NOT APPROVED FOR CLIENT", "", 0, "R", false, 0, "")
		}
		pdf.SetXY(24, 24)
	})
	pdf.SetFooterFunc(func() {
		pdf.SetY(-15)
		pdf.SetFont("body", "", 8)
		pdf.SetTextColor(110, 118, 128)
		pdf.CellFormat(81, 5, "Koya Talent  |  "+p.Ref, "", 0, "L", false, 0, "")
		pdf.CellFormat(81, 5, fmt.Sprintf("Page %d of {nb}", pdf.PageNo()), "", 0, "R", false, 0, "")
	})
	pdf.AddPage()

	pdf.SetFont("body", "B", 10)
	pdf.SetTextColor(20, 92, 104)
	pdf.CellFormat(0, 6, "Koya Talent", "", 1, "L", false, 0, "")
	pdf.Ln(12)
	pdf.SetFont("body", "B", 24)
	pdf.SetTextColor(22, 28, 36)
	pdf.MultiCell(0, 10.5, "Proposal for "+bmp(in.ClientName), "", "L", false)
	pdf.SetFont("body", "", 13)
	pdf.SetTextColor(80, 88, 98)
	pdf.MultiCell(0, 8, bmp(in.CompanyName), "", "L", false)
	pdf.Ln(4)
	pdf.SetFont("body", "", 10)
	meta := "Prepared by " + bmp(in.SalespersonName)
	if in.DateOfCall != "" {
		meta += "\nDate: " + longDate(in.DateOfCall)
	}
	pdf.MultiCell(0, lineH, meta, "", "L", false)
	pdf.Ln(4)
	pdf.SetDrawColor(205, 212, 218)
	pdf.Line(24, pdf.GetY(), 186, pdf.GetY())
	pdf.Ln(4)

	for i, s := range p.Sections {
		if pdf.GetY() > 245 { // keep a heading with its text
			pdf.AddPage()
		}
		pdf.Ln(4)
		pdf.SetFont("body", "B", 14)
		pdf.SetTextColor(20, 92, 104)
		pdf.MultiCell(0, 8, fmt.Sprintf("%d. %s", i+1, s.Title), "", "L", false)
		pdf.Ln(1)
		writeBody(pdf, bmp(s.Content))
	}

	if pdf.GetY() > 235 {
		pdf.AddPage()
	}
	pdf.Ln(6)
	writeBody(pdf, "Looking forward to working together.\n\nWarm regards,\n\n**"+strings.ReplaceAll(bmp(in.SalespersonName), "*", "")+"**\nKoya Talent")

	var buf bytes.Buffer
	if err := pdf.Output(&buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// writeBody lays out the small markdown subset the app allows.
func writeBody(pdf *fpdf.Fpdf, text string) {
	pdf.SetTextColor(38, 45, 54)
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		indent, lead := 0.0, ""
		switch {
		case line == "":
			pdf.Ln(2.6)
			continue
		case strings.HasPrefix(line, "#"):
			pdf.Ln(1)
			pdf.SetFont("body", "B", 11)
			pdf.MultiCell(0, 6.5, strings.TrimSpace(strings.TrimLeft(line, "#")), "", "L", false)
			continue
		case strings.HasPrefix(line, "- "), strings.HasPrefix(line, "* "):
			indent, lead, line = 6, "•", strings.TrimSpace(line[2:])
		default:
			if m := numbered.FindStringSubmatch(line); m != nil {
				indent, lead, line = 8, m[1]+".", m[2]
			}
		}
		pdf.SetFont("body", "", 10.5)
		if lead != "" {
			pdf.SetX(24 + 1)
			pdf.CellFormat(indent, lineH, lead, "", 0, "L", false, 0, "")
		}
		pdf.SetLeftMargin(24 + indent)
		pdf.SetX(24 + indent)
		for i, part := range strings.Split(line, "**") {
			if part == "" {
				continue
			}
			style := ""
			if i%2 == 1 {
				style = "B"
			}
			pdf.SetFont("body", style, 10.5)
			pdf.Write(lineH, part)
		}
		pdf.SetLeftMargin(24)
		pdf.Ln(lineH)
	}
}
