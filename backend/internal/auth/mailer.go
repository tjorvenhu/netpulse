package auth

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net"
	"net/smtp"
	"strings"
	"time"
)

// Message is a plain text mail.
type Message struct {
	To      string
	Subject string
	Text    string
}

// Mail queues a plain text mail for another package (organization
// invitations). Like the account mails it is sent in the background, and a
// failure is logged, not returned.
func (s *Service) Mail(ctx context.Context, m Message) { s.send(ctx, m) }

// PageURL returns the absolute URL of a page of the website (ScopeWeb) or the
// operations center (ScopeAdmin).
func (s *Service) PageURL(scope, path string) string {
	base := s.opt.PublicURL
	if scope == ScopeAdmin && s.opt.AdminURL != "" {
		base = s.opt.AdminURL
	}
	return strings.TrimRight(base, "/") + path
}

// Mailer sends mail. Implementations must be safe for concurrent use.
type Mailer interface {
	Send(ctx context.Context, m Message) error
}

// LogMailer writes mails to the log instead of sending them. It is the
// development default: the verification or reset link appears in the server
// log. Do not use it in production, the log then contains live tokens.
type LogMailer struct{ Logger *slog.Logger }

// Send implements Mailer.
func (m LogMailer) Send(_ context.Context, msg Message) error {
	log := m.Logger
	if log == nil {
		log = slog.Default()
	}
	log.Warn("mail not sent, no mailer configured (development mode)", "to", msg.To, "subject", msg.Subject, "text", msg.Text)
	return nil
}

// SMTPOptions configure SMTPMailer.
type SMTPOptions struct {
	Host string
	Port int // default 587
	// TLS is "starttls" (default, refuses to send without it), "tls"
	// (implicit TLS, port 465) or "none" (plain, for a local relay only).
	TLS      string
	Username string
	Password string
	// From is the sender, either "addr@example.org" or "Name <addr@example.org>".
	From string
	// Timeout bounds one delivery. Default 15 s.
	Timeout time.Duration
}

// SMTPMailer sends mail through an SMTP relay.
type SMTPMailer struct{ opt SMTPOptions }

// NewSMTPMailer validates the options.
func NewSMTPMailer(o SMTPOptions) (*SMTPMailer, error) {
	if o.Host == "" || o.From == "" {
		return nil, errors.New("auth: smtp host and sender are required")
	}
	if o.Port == 0 {
		o.Port = 587
	}
	if o.TLS == "" {
		o.TLS = "starttls"
	}
	if o.TLS != "starttls" && o.TLS != "tls" && o.TLS != "none" {
		return nil, fmt.Errorf("auth: smtp tls mode %q is not one of starttls, tls, none", o.TLS)
	}
	if o.Timeout <= 0 {
		o.Timeout = 15 * time.Second
	}
	if strings.ContainsAny(o.From, "\r\n") {
		return nil, errors.New("auth: smtp sender contains a line break")
	}
	return &SMTPMailer{opt: o}, nil
}

func envelopeAddr(s string) string {
	if i, j := strings.LastIndexByte(s, '<'), strings.LastIndexByte(s, '>'); i >= 0 && j > i {
		return strings.TrimSpace(s[i+1 : j])
	}
	return strings.TrimSpace(s)
}

// Send implements Mailer.
func (m *SMTPMailer) Send(ctx context.Context, msg Message) error {
	// Header injection: a recipient or subject must never carry a line break.
	if strings.ContainsAny(msg.To, "\r\n") || strings.ContainsAny(msg.Subject, "\r\n") {
		return errors.New("auth: mail header contains a line break")
	}
	o := m.opt
	addr := net.JoinHostPort(o.Host, fmt.Sprint(o.Port))
	deadline := time.Now().Add(o.Timeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	dialer := &net.Dialer{Deadline: deadline}
	tlsConf := &tls.Config{ServerName: o.Host, MinVersion: tls.VersionTLS12}

	var conn net.Conn
	var err error
	if o.TLS == "tls" {
		conn, err = (&tls.Dialer{NetDialer: dialer, Config: tlsConf}).DialContext(ctx, "tcp", addr)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("auth: smtp dial: %w", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(deadline)

	c, err := smtp.NewClient(conn, o.Host)
	if err != nil {
		return fmt.Errorf("auth: smtp greeting: %w", err)
	}
	defer c.Close()
	if o.TLS == "starttls" {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return errors.New("auth: smtp server does not offer STARTTLS")
		}
		if err := c.StartTLS(tlsConf); err != nil {
			return fmt.Errorf("auth: smtp starttls: %w", err)
		}
	}
	if o.Username != "" {
		if o.TLS == "none" {
			return errors.New("auth: refusing to send smtp credentials without TLS")
		}
		if err := c.Auth(smtp.PlainAuth("", o.Username, o.Password, o.Host)); err != nil {
			return fmt.Errorf("auth: smtp auth: %w", err)
		}
	}
	if err := c.Mail(envelopeAddr(o.From)); err != nil {
		return fmt.Errorf("auth: smtp mail from: %w", err)
	}
	if err := c.Rcpt(envelopeAddr(msg.To)); err != nil {
		return fmt.Errorf("auth: smtp rcpt to: %w", err)
	}
	w, err := c.Data()
	if err != nil {
		return fmt.Errorf("auth: smtp data: %w", err)
	}
	var b strings.Builder
	b.WriteString("From: " + o.From + "\r\n")
	b.WriteString("To: " + msg.To + "\r\n")
	b.WriteString("Subject: " + mime.QEncoding.Encode("utf-8", msg.Subject) + "\r\n")
	b.WriteString("Date: " + time.Now().UTC().Format(time.RFC1123Z) + "\r\n")
	b.WriteString("MIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: 8bit\r\n")
	b.WriteString("Auto-Submitted: auto-generated\r\n\r\n")
	b.WriteString(strings.ReplaceAll(strings.ReplaceAll(msg.Text, "\r\n", "\n"), "\n", "\r\n"))
	if _, err := w.Write([]byte(b.String())); err != nil {
		return fmt.Errorf("auth: smtp body: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("auth: smtp end of data: %w", err)
	}
	return c.Quit()
}
