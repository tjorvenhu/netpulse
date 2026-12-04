package notify

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/http"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/notify/safedial"
)

// sendError is a failed attempt. Its text is written to the database and
// shown to the channel owner, so it is built from fixed words, status codes
// and network errors, never from request URLs or bodies.
type sendError struct {
	msg        string
	permanent  bool          // repeating the attempt cannot help
	retryAfter time.Duration // the receiver asked for this pause
}

func (e *sendError) Error() string { return e.msg }

func temporary(format string, args ...any) *sendError {
	return &sendError{msg: fmt.Sprintf(format, args...)}
}

func permanent(format string, args ...any) *sendError {
	return &sendError{msg: fmt.Sprintf(format, args...), permanent: true}
}

// scrub removes secrets from a text, as the last line of defense: errors of
// the network stack can quote the URL they failed on.
func scrub(text string, secrets []string) string {
	for _, s := range secrets {
		if s != "" {
			text = strings.ReplaceAll(text, s, "[redacted]")
		}
	}
	if r := []rune(text); len(r) > 300 {
		text = string(r[:300])
	}
	return text
}

// send delivers one message to one channel. It checks the configuration
// again, so a channel that was valid when it was stored but is not under
// today's rules is refused.
func (e *Engine) send(ctx context.Context, c *channelRow, deliveryID uuid.UUID, eventType string, m Message, now time.Time) error {
	platform := c.OwnerUserID == nil
	cfg, err := e.checkConfig(c.Kind, c.cfg, platform)
	if err != nil {
		return permanent("%s", strings.TrimPrefix(err.Error(), ErrInvalidChannel.Error()+": "))
	}
	r := render(e.o, m)
	policy := e.policyFor(c.Kind, platform)
	switch c.Kind {
	case KindEmail:
		return e.sendMail(ctx, cfg.To, deliveryID, r, now)
	case KindWebhook:
		body, err := json.Marshal(webhookBody{ID: deliveryID.String(), Type: eventType, CreatedAt: now, Event: m.Event, Items: m.Items,
			Omitted: m.Omitted, Subject: r.Subject, Text: r.Text})
		if err != nil {
			return permanent("payload cannot be encoded")
		}
		ts := strconv.FormatInt(now.Unix(), 10)
		prefix := "X-" + headerToken(e.o.BrandName) + "-"
		h := http.Header{}
		h.Set("Content-Type", "application/json")
		h.Set(prefix+"Event", eventType)
		h.Set(prefix+"Delivery", deliveryID.String())
		h.Set(prefix+"Timestamp", ts)
		h.Set(prefix+"Signature", Sign(cfg.Secret, ts, body))
		return e.post(ctx, policy, http.MethodPost, cfg.URL, h, body)
	case KindDiscord:
		// allowed_mentions stays empty: a title from another system must not ping a whole server.
		body, _ := json.Marshal(map[string]any{"content": truncate(r.Text, 1900), "allowed_mentions": map[string]any{"parse": []string{}}})
		return e.post(ctx, policy, http.MethodPost, cfg.URL, jsonHeader(), body)
	case KindSlack:
		body, _ := json.Marshal(map[string]any{"text": slackEscape(truncate(r.Text, 3500))})
		return e.post(ctx, policy, http.MethodPost, cfg.URL, jsonHeader(), body)
	case KindMatrix:
		// The delivery id is the transaction id, so a repeated attempt does not post twice.
		u := cfg.Homeserver + "/_matrix/client/v3/rooms/" + url.PathEscape(cfg.RoomID) + "/send/m.room.message/" + url.PathEscape(deliveryID.String())
		body, _ := json.Marshal(map[string]any{"msgtype": "m.text", "body": truncate(r.Text, 16000),
			"format": "org.matrix.custom.html", "formatted_body": matrixHTML(r.HTML)})
		h := jsonHeader()
		h.Set("Authorization", "Bearer "+cfg.AccessToken)
		return e.post(ctx, policy, http.MethodPut, u, h, body)
	}
	return permanent("unknown channel kind")
}

// webhookBody is the JSON document of the generic webhook.
type webhookBody struct {
	ID        string      `json:"id"`   // delivery id, the same on every attempt
	Type      string      `json:"type"` // event type, digest.hourly, digest.daily, summary.burst or test
	CreatedAt time.Time   `json:"created_at"`
	Event     *EventView  `json:"event,omitempty"`
	Items     []EventView `json:"items,omitempty"`
	Omitted   int         `json:"omitted,omitempty"`
	Subject   string      `json:"subject"`
	Text      string      `json:"text"`
}

func jsonHeader() http.Header {
	h := http.Header{}
	h.Set("Content-Type", "application/json")
	return h
}

func truncate(s string, max int) string {
	if r := []rune(s); len(r) > max {
		return string(r[:max-1]) + "…"
	}
	return s
}

func slackEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

// matrixHTML drops the document frame: Matrix wants a fragment.
func matrixHTML(doc string) string {
	doc = strings.TrimPrefix(doc, "<!doctype html><html><body>")
	return strings.TrimSuffix(doc, "</body></html>")
}

func headerToken(brand string) string {
	var b strings.Builder
	for _, r := range brand {
		if r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "NetPulse"
	}
	return b.String()
}

// Sign returns the value of the signature header of a webhook request:
// "sha256=" and the hex HMAC-SHA256 of timestamp + "." + body under the
// secret of the channel. The timestamp is the value of the timestamp header.
func Sign(secret, timestamp string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp))
	mac.Write([]byte("."))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// VerifySignature is what a receiver does: it compares the signature header
// in constant time and refuses timestamps that are further than tolerance
// from now, which stops replays of recorded requests.
func VerifySignature(secret, timestamp string, body []byte, signature string, now time.Time, tolerance time.Duration) bool {
	ts, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil {
		return false
	}
	if d := now.Sub(time.Unix(ts, 0)); d > tolerance || d < -tolerance {
		return false
	}
	return hmac.Equal([]byte(Sign(secret, timestamp, body)), []byte(signature))
}

func (e *Engine) userAgent() string {
	ua := headerToken(e.o.BrandName) + "-notify/1.0"
	if e.o.SiteURL != "" {
		ua += " (+" + e.o.SiteURL + ")"
	}
	return ua
}

// post sends one request through the address guard: the URL is checked, the
// connection goes to an address that passed the check at connect time,
// redirects are not followed and the response body is read up to a small cap
// and thrown away.
func (e *Engine) post(ctx context.Context, policy safedial.Policy, method, rawURL string, h http.Header, body []byte) error {
	if _, err := policy.CheckURL(rawURL); err != nil {
		return permanent("url refused by the address guard")
	}
	ctx, cancel := context.WithTimeout(ctx, e.o.SendTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, rawURL, bytes.NewReader(body))
	if err != nil {
		return permanent("request cannot be built")
	}
	req.Header = h
	req.Header.Set("User-Agent", e.userAgent())
	client := safedial.NewClient(policy, e.o.SendTimeout)
	defer client.CloseIdleConnections()
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, safedial.ErrBlockedAddress) || errors.Is(err, safedial.ErrBlockedURL) {
			return permanent("address refused by the address guard")
		}
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // without the URL
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return temporary("timeout after %s", e.o.SendTimeout)
		}
		return temporary("request failed: %v", err)
	}
	safedial.Drain(resp.Body, 64<<10)
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return nil
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		return permanent("http status %d: redirects are not followed", resp.StatusCode)
	case resp.StatusCode == http.StatusTooManyRequests:
		se := temporary("http status 429")
		se.retryAfter = retryAfter(resp.Header.Get("Retry-After"))
		return se
	case resp.StatusCode == http.StatusRequestTimeout || resp.StatusCode == http.StatusTooEarly || resp.StatusCode >= 500:
		return temporary("http status %d", resp.StatusCode)
	}
	return permanent("http status %d", resp.StatusCode)
}

func retryAfter(v string) time.Duration {
	// Discord answers with fractions of a second.
	if s, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil && s > 0 {
		return time.Duration(s * float64(time.Second))
	}
	return 0
}

// ---------------------------------------------------------------------------
// Email
// ---------------------------------------------------------------------------

func qp(s string) string {
	var b strings.Builder
	w := quotedprintable.NewWriter(&b)
	_, _ = w.Write([]byte(strings.ReplaceAll(s, "\n", "\r\n")))
	_ = w.Close()
	return b.String()
}

// buildMail returns an RFC 5322 message with a plain text and an HTML part.
func buildMail(o Options, to string, id uuid.UUID, r Rendered, now time.Time) []byte {
	from := mail.Address{Name: o.SMTP.FromName, Address: o.SMTP.From}
	domain := "localhost"
	if i := strings.LastIndex(o.SMTP.From, "@"); i >= 0 && i < len(o.SMTP.From)-1 {
		domain = o.SMTP.From[i+1:]
	}
	boundary := "np-" + strings.ReplaceAll(id.String(), "-", "")
	var b strings.Builder
	hdr := func(k, v string) { b.WriteString(k + ": " + v + "\r\n") }
	hdr("From", from.String())
	hdr("To", (&mail.Address{Address: to}).String())
	hdr("Subject", mime.QEncoding.Encode("utf-8", strings.Join(strings.Fields(r.Subject), " ")))
	hdr("Date", now.UTC().Format(time.RFC1123Z))
	hdr("Message-ID", "<"+id.String()+"@"+domain+">")
	hdr("MIME-Version", "1.0")
	hdr("Auto-Submitted", "auto-generated")
	hdr("Content-Type", `multipart/alternative; boundary="`+boundary+`"`)
	b.WriteString("\r\n")
	part := func(ctype, body string) {
		b.WriteString("--" + boundary + "\r\n")
		b.WriteString("Content-Type: " + ctype + "; charset=utf-8\r\n")
		b.WriteString("Content-Transfer-Encoding: quoted-printable\r\n\r\n")
		b.WriteString(qp(body))
		b.WriteString("\r\n")
	}
	part("text/plain", r.Text)
	part("text/html", r.HTML)
	b.WriteString("--" + boundary + "--\r\n")
	return []byte(b.String())
}

// sendMail hands one message to the configured mail server. STARTTLS is
// required unless the options say otherwise, and the certificate is verified.
func (e *Engine) sendMail(ctx context.Context, to string, id uuid.UUID, r Rendered, now time.Time) error {
	o := e.o.SMTP
	if o.Addr == "" || o.From == "" {
		return permanent("%s", strings.TrimPrefix(ErrNoSMTP.Error(), "notify: "))
	}
	host, _, err := net.SplitHostPort(o.Addr)
	if err != nil {
		return permanent("mail server address is not host:port")
	}
	ctx, cancel := context.WithTimeout(ctx, o.Timeout)
	defer cancel()
	tlsConf := o.TLSConfig.Clone()
	if tlsConf == nil {
		tlsConf = &tls.Config{}
	}
	if tlsConf.ServerName == "" {
		tlsConf.ServerName = host
	}
	if tlsConf.MinVersion == 0 {
		tlsConf.MinVersion = tls.VersionTLS12
	}
	var conn net.Conn
	d := &net.Dialer{Timeout: o.Timeout}
	if o.ImplicitTLS {
		conn, err = (&tls.Dialer{NetDialer: d, Config: tlsConf}).DialContext(ctx, "tcp", o.Addr)
	} else {
		conn, err = d.DialContext(ctx, "tcp", o.Addr)
	}
	if err != nil {
		return temporary("mail server not reachable: %v", err)
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	c, err := smtp.NewClient(conn, host)
	if err != nil {
		_ = conn.Close()
		return smtpError("greeting", err)
	}
	defer c.Close()
	if o.HelloName != "" {
		if err := c.Hello(o.HelloName); err != nil {
			return smtpError("hello", err)
		}
	}
	if !o.ImplicitTLS {
		if ok, _ := c.Extension("STARTTLS"); ok {
			if err := c.StartTLS(tlsConf); err != nil {
				return temporary("starttls failed: %v", err)
			}
		} else if !o.AllowPlaintext {
			return permanent("mail server does not offer STARTTLS")
		}
	}
	if o.Username != "" {
		if err := c.Auth(smtp.PlainAuth("", o.Username, o.Password, host)); err != nil {
			return smtpError("auth", err)
		}
	}
	if err := c.Mail(o.From); err != nil {
		return smtpError("mail from", err)
	}
	if err := c.Rcpt(to); err != nil {
		return smtpError("rcpt to", err)
	}
	w, err := c.Data()
	if err != nil {
		return smtpError("data", err)
	}
	if _, err := w.Write(buildMail(e.o, to, id, r, now)); err != nil {
		return temporary("mail server: write failed: %v", err)
	}
	if err := w.Close(); err != nil {
		return smtpError("data", err)
	}
	_ = c.Quit()
	return nil
}

// smtpError keeps the reply code of the server and drops its text, which can
// quote the recipient. A 5xx reply to the recipient or to the message is
// permanent. A 5xx reply earlier in the dialog (greeting, login, sender) is a
// problem of the server configuration, and the message is tried again.
func smtpError(step string, err error) *sendError {
	var te *textproto.Error
	if errors.As(err, &te) {
		se := temporary("mail server refused %s: %d", step, te.Code)
		se.permanent = te.Code >= 500 && (step == "rcpt to" || step == "data")
		return se
	}
	return temporary("mail server: %s failed: %v", step, err)
}
