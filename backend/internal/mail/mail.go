// Package mail sends the application's e-mails over SMTP.
package mail

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"mime"
	"mime/quotedprintable"
	"net"
	netmail "net/mail"
	"net/smtp"
	"strconv"
	"strings"
	"time"
)

// timeout bounds one delivery, connection included.
const timeout = 20 * time.Second

// Message is one e-mail. Body lines are plain text; the HTML part is built
// from the same fields, so nothing a caller passes is ever read as markup.
type Message struct {
	To      string
	Subject string
	Heading string
	Lines   []string
	Code    string // a one-time code, shown large
	Button  string // label of the link
	URL     string // where the button leads
	Footer  string
}

// Sender delivers a message.
type Sender interface {
	Send(ctx context.Context, m Message) error
}

// Config is the SMTP account. Port 465 uses TLS from the start; any other port
// must offer STARTTLS before the password is sent.
type Config struct {
	Host, Port, Username, Password, From string
}

// Configured reports whether there is enough to send.
func (c Config) Configured() bool { return c.Host != "" && c.From != "" }

// SMTP sends through one SMTP server.
type SMTP struct {
	cfg  Config
	from netmail.Address
}

// NewSMTP checks the configuration.
func NewSMTP(c Config) (*SMTP, error) {
	if !c.Configured() {
		return nil, errors.New("mail: EMAIL_SMTP_SERVER and EMAIL_SENDER_EMAIL are required")
	}
	if c.Port == "" {
		c.Port = "587"
	}
	if _, err := strconv.ParseUint(c.Port, 10, 16); err != nil {
		return nil, errors.New("mail: EMAIL_SMTP_PORT is not a port number")
	}
	from, err := netmail.ParseAddress(c.From)
	if err != nil {
		return nil, errors.New("mail: EMAIL_SENDER_EMAIL is not an e-mail address")
	}
	if from.Name == "" {
		from.Name = "Enebula Charge"
	}
	return &SMTP{cfg: c, from: *from}, nil
}

// Send delivers m.
func (s *SMTP) Send(ctx context.Context, m Message) error {
	to, err := netmail.ParseAddress(m.To)
	if err != nil {
		return errors.New("mail: the recipient is not an e-mail address")
	}
	body, err := render(s.from, *to, m)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	addr := net.JoinHostPort(s.cfg.Host, s.cfg.Port)
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("mail: connecting: %w", err)
	}
	defer func() { _ = conn.Close() }()
	deadline, _ := ctx.Deadline()
	_ = conn.SetDeadline(deadline)
	tlsCfg := &tls.Config{ServerName: s.cfg.Host, MinVersion: tls.VersionTLS12}
	if s.cfg.Port == "465" {
		conn = tls.Client(conn, tlsCfg)
	}
	c, err := smtp.NewClient(conn, s.cfg.Host)
	if err != nil {
		return fmt.Errorf("mail: greeting: %w", err)
	}
	defer func() { _ = c.Close() }()
	encrypted := s.cfg.Port == "465"
	if ok, _ := c.Extension("STARTTLS"); ok && !encrypted {
		if err := c.StartTLS(tlsCfg); err != nil {
			return fmt.Errorf("mail: STARTTLS: %w", err)
		}
		encrypted = true
	}
	if s.cfg.Username != "" {
		if !encrypted {
			return errors.New("mail: the server offers no encryption; refusing to send the password")
		}
		if err := c.Auth(smtp.PlainAuth("", s.cfg.Username, s.cfg.Password, s.cfg.Host)); err != nil {
			return fmt.Errorf("mail: signing in: %w", err)
		}
	}
	if err := c.Mail(s.from.Address); err != nil {
		return fmt.Errorf("mail: sender: %w", err)
	}
	if err := c.Rcpt(to.Address); err != nil {
		return fmt.Errorf("mail: recipient: %w", err)
	}
	w, err := c.Data()
	if err != nil {
		return fmt.Errorf("mail: data: %w", err)
	}
	if _, err := w.Write(body); err != nil {
		return fmt.Errorf("mail: writing: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("mail: finishing: %w", err)
	}
	return c.Quit()
}

var oneLine = strings.NewReplacer("\r", " ", "\n", " ")

func render(from, to netmail.Address, m Message) ([]byte, error) {
	var b bytes.Buffer
	r := make([]byte, 16)
	if _, err := rand.Read(r); err != nil {
		return nil, err
	}
	id := hex.EncodeToString(r)
	boundary := "ebc-" + id
	_, domain, _ := strings.Cut(from.Address, "@")
	fmt.Fprintf(&b, "From: %s\r\nTo: %s\r\nSubject: %s\r\nDate: %s\r\nMessage-ID: <%s@%s>\r\n",
		from.String(), to.String(), mime.QEncoding.Encode("utf-8", oneLine.Replace(m.Subject)),
		time.Now().UTC().Format(time.RFC1123Z), id, domain)
	fmt.Fprintf(&b, "Auto-Submitted: auto-generated\r\nMIME-Version: 1.0\r\nContent-Type: multipart/alternative; boundary=%q\r\n\r\n", boundary)
	for _, part := range []struct{ kind, body string }{{"text/plain", plain(m)}, {"text/html", page(m)}} {
		fmt.Fprintf(&b, "--%s\r\nContent-Type: %s; charset=utf-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n", boundary, part.kind)
		q := quotedprintable.NewWriter(&b)
		if _, err := q.Write([]byte(part.body)); err != nil {
			return nil, err
		}
		if err := q.Close(); err != nil {
			return nil, err
		}
		b.WriteString("\r\n")
	}
	fmt.Fprintf(&b, "--%s--\r\n", boundary)
	return b.Bytes(), nil
}

func plain(m Message) string {
	parts := []string{m.Heading}
	parts = append(parts, m.Lines...)
	if m.Code != "" {
		parts = append(parts, m.Code)
	}
	if m.URL != "" {
		parts = append(parts, m.Button+": "+m.URL)
	}
	if m.Footer != "" {
		parts = append(parts, m.Footer)
	}
	return strings.Join(parts, "\n\n") + "\n"
}

func page(m Message) string {
	e := html.EscapeString
	var b strings.Builder
	b.WriteString(`<!doctype html><html><body style="margin:0;padding:24px;background:#f3f6f5;font-family:Arial,Helvetica,sans-serif;color:#0b1d3a">`)
	b.WriteString(`<div style="max-width:520px;margin:0 auto;background:#ffffff;border-radius:20px;padding:32px">`)
	b.WriteString(`<p style="margin:0 0 24px;font-size:18px;font-weight:bold">Enebula <span style="color:#15803d">Charge</span></p>`)
	b.WriteString(`<h1 style="margin:0 0 16px;font-size:22px">` + e(m.Heading) + `</h1>`)
	for _, l := range m.Lines {
		b.WriteString(`<p style="margin:0 0 12px;line-height:1.5">` + e(l) + `</p>`)
	}
	if m.Code != "" {
		b.WriteString(`<p style="margin:20px 0;padding:16px;background:#cde5dc;border-radius:14px;text-align:center;font-size:32px;font-weight:bold;letter-spacing:8px">` + e(m.Code) + `</p>`)
	}
	if m.URL != "" {
		b.WriteString(`<p style="margin:24px 0"><a href="` + e(m.URL) + `" style="display:inline-block;background:#15803d;color:#ffffff;text-decoration:none;border-radius:999px;padding:12px 24px;font-weight:bold">` + e(m.Button) + `</a></p>`)
	}
	if m.Footer != "" {
		b.WriteString(`<p style="margin:24px 0 0;font-size:12px;color:#475569">` + e(m.Footer) + `</p>`)
	}
	b.WriteString(`</div></body></html>`)
	return b.String()
}
