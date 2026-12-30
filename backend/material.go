package main

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ledongthuc/pdf"
)

const (
	maxFile      = 5 << 20
	maxMaterials = 5
	maxText      = 200_000
	maxTotal     = 15 << 20 // Claude accepts 32 MB per request, and base64 adds a third
)

func checkTotal(ms ...[]Material) error {
	count, size := 0, 0
	for _, list := range ms {
		for _, m := range list {
			count, size = count+1, size+m.Size
		}
	}
	if count > maxMaterials {
		return badRequest("A proposal can have at most %d pieces of supporting material.", maxMaterials)
	}
	if size > maxTotal {
		return badRequest("The supporting material adds up to more than 15 MB. Remove or shrink a file.")
	}
	return nil
}

// readMaterial turns an upload into something Claude can read, or explains why not.
func readMaterial(name string, data []byte) (Material, error) {
	name = strings.TrimSpace(filepath.Base(strings.ReplaceAll(name, "\\", "/")))
	if r := []rune(name); len(r) > 120 {
		name = string(r[len(r)-120:])
	}
	if len(data) == 0 {
		return Material{}, badRequest("%s is empty.", name)
	}
	if len(data) > maxFile {
		return Material{}, badRequest("%s is larger than 5 MB.", name)
	}
	m := Material{Name: name, Size: len(data)}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".pdf":
		if !bytes.HasPrefix(data, []byte("%PDF-")) {
			return m, badRequest("%s is not a valid PDF.", name)
		}
		if bytes.Contains(data, []byte("/Encrypt")) {
			return m, badRequest("%s is password-protected. Save an unprotected copy and upload that.", name)
		}
		m.Kind, m.Data, m.Text = "pdf", data, pdfText(data)
		return m, nil
	case ".docx":
		text, err := docxText(data)
		if err != nil {
			return m, badRequest("%s could not be read as a Word document.", name)
		}
		m.Text = text
	case ".txt", ".md", ".csv":
		m.Text = string(data)
	case ".doc":
		return m, badRequest("%s is in the old Word format. Save it as .docx or PDF first.", name)
	default:
		return m, badRequest("%s is not supported. Use PDF, Word (.docx), .txt, .md or .csv.", name)
	}
	m.Kind = "text"
	m.Text = strings.TrimSpace(strings.TrimPrefix(m.Text, "\ufeff"))
	if !utf8.ValidString(m.Text) || strings.ContainsRune(m.Text, 0) {
		return m, badRequest("%s is not plain UTF-8 text.", name)
	}
	if m.Text == "" {
		return m, badRequest("%s contains no readable text.", name)
	}
	if len(m.Text) > maxText {
		return m, badRequest("%s has too much text. Keep it under %d characters.", name, maxText)
	}
	return m, nil
}

// pdfText is only used to check figures; Claude reads the PDF itself. It returns
// "" for scans and for files the parser cannot handle.
func pdfText(data []byte) string {
	done := make(chan string, 1)
	go func() {
		defer func() {
			if recover() != nil { // the parser panics on some damaged files
				done <- ""
			}
		}()
		r, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			done <- ""
			return
		}
		t, err := r.GetPlainText()
		if err != nil {
			done <- ""
			return
		}
		b, _ := io.ReadAll(io.LimitReader(t, maxText))
		done <- strings.TrimSpace(strings.ReplaceAll(strings.ToValidUTF8(string(b), ""), "\x00", ""))
	}()
	select {
	case s := <-done:
		return s
	case <-time.After(5 * time.Second):
		return ""
	}
}

func docxText(data []byte) (string, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", err
	}
	f, err := zr.Open("word/document.xml")
	if err != nil {
		return "", err
	}
	defer f.Close()
	dec := xml.NewDecoder(io.LimitReader(f, 20<<20)) // guards against zip bombs
	var sb strings.Builder
	inText := false
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return sb.String(), nil
		}
		if err != nil {
			return "", err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "t":
				inText = true
			case "tab":
				sb.WriteByte('\t')
			case "br":
				sb.WriteByte('\n')
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "t":
				inText = false
			case "p":
				sb.WriteByte('\n')
			}
		case xml.CharData:
			if inText {
				sb.Write(t)
			}
		}
	}
}
