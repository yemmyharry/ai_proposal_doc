package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"strings"
	"time"
)

type Email struct {
	To, ToName, Subject, Text string
	Filename                  string
	PDF                       []byte
}

// buildEmail fills assets/client-email-template.md.
func buildEmail(p *Proposal, link string) Email {
	in := p.Intake
	return Email{
		To: in.ClientEmail, ToName: in.ClientName, Subject: "Proposal for " + in.CompanyName,
		Text: fmt.Sprintf(`Hi %s,

Thanks again for taking the time to speak with us. Based on our conversation, we have put together a customized proposal for your review.

You can view the proposal here: %s

This document outlines the project scope, timeline, pricing details, and recommended approach. A PDF copy is attached.

If you have any questions or would like to make adjustments, feel free to reach out. We are happy to iterate with you.

Looking forward to hearing your thoughts.

Best regards,

%s

Koya Talent`, in.ClientName, link, in.SalespersonName),
	}
}

func (e Email) html(link string) string {
	body := html.EscapeString(e.Text)
	l := html.EscapeString(link)
	body = strings.Replace(body, l, `<a href="`+l+`">`+l+`</a>`, 1)
	body = "<p>" + strings.ReplaceAll(body, "\n\n", "</p><p>") + "</p>"
	return `<div style="font-family:Arial,sans-serif;font-size:15px;line-height:1.55;color:#1f2933">` + body + `</div>`
}

// Mailer uses Brevo's HTTPS API: Render's free plan blocks outbound SMTP.
type Mailer struct {
	key, from, url string
	http           *http.Client
}

func newMailer(cfg Config) *Mailer {
	return &Mailer{cfg.BrevoKey, cfg.EmailFrom, cfg.BrevoURL, &http.Client{Timeout: 25 * time.Second}}
}

func (m *Mailer) ready() bool { return m.key != "" && m.from != "" }

var errUnknownDelivery = errors.New("The email service did not answer, so the email may or may not have been sent. Check the Brevo log before you send it again")

func (m *Mailer) Send(ctx context.Context, e Email, link string) (string, error) {
	if !m.ready() {
		return "", errors.New("Email is not set up. Add BREVO_API_KEY and EMAIL_FROM on the server, or share the client link yourself and mark it as delivered")
	}
	type person struct {
		Name  string `json:"name,omitempty"`
		Email string `json:"email"`
	}
	msg := map[string]any{
		"sender":      person{"Koya Talent", m.from},
		"to":          []person{{e.ToName, e.To}},
		"subject":     e.Subject,
		"textContent": e.Text,
		"htmlContent": e.html(link),
	}
	if e.Filename != "" {
		msg["attachment"] = []map[string]string{{"name": e.Filename, "content": base64.StdEncoding.EncodeToString(e.PDF)}}
	}
	body, err := json.Marshal(msg)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.url, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("api-key", m.key)
	req.Header.Set("Content-Type", "application/json")
	res, err := m.http.Do(req)
	if err != nil {
		return "", errUnknownDelivery
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	if res.StatusCode >= 500 {
		return "", fmt.Errorf("%w (HTTP %d)", errUnknownDelivery, res.StatusCode)
	}
	if res.StatusCode >= 300 {
		var e struct{ Message string }
		json.Unmarshal(raw, &e)
		if e.Message == "" {
			e.Message = "no details given"
		}
		return "", fmt.Errorf("The email service rejected the message (HTTP %d): %s", res.StatusCode, e.Message)
	}
	var ok struct {
		MessageID string `json:"messageId"`
	}
	json.Unmarshal(raw, &ok)
	return ok.MessageID, nil
}
