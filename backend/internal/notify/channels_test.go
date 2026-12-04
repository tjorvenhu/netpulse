package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"net/netip"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

func TestWebhookChannelSignsItsRequests(t *testing.T) {
	pool := testdb.Postgres(t)
	clock, recv := newClock(), newReceiver(t)
	e := newEngine(t, pool, clock, nil)
	secret := "0123456789abcdef0123456789abcdef"
	ch := addChannel(t, e, nil, KindWebhook, ChannelConfig{URL: recv.URL + "/hooks/in", Secret: secret})
	addRule(t, e, nil, ch, "", 0, "")
	round(t, e)
	clock.Advance(time.Minute)
	addIncident(t, pool, clock, incidentRow{})
	round(t, e)

	reqs := recv.requests()
	if len(reqs) != 1 {
		t.Fatalf("%d requests", len(reqs))
	}
	r := reqs[0]
	ts, sig := r.Header.Get("X-NetPulse-Timestamp"), r.Header.Get("X-NetPulse-Signature")
	if r.Method != "POST" || r.Path != "/hooks/in" || r.Header.Get("Content-Type") != "application/json" ||
		r.Header.Get("X-NetPulse-Event") != EventIncidentCreated || r.Header.Get("User-Agent") != "NetPulse-notify/1.0 (+https://netpulse.example)" {
		t.Errorf("request = %s %s %v", r.Method, r.Path, r.Header)
	}
	if id := queryOne[string](t, pool, `SELECT id::text FROM notification_deliveries`); r.Header.Get("X-NetPulse-Delivery") != id {
		t.Errorf("delivery header %q, want %s", r.Header.Get("X-NetPulse-Delivery"), id)
	}
	// The receiver's side: valid as sent, invalid after any change, invalid when replayed later.
	if !VerifySignature(secret, ts, r.Body, sig, clock.Now(), 5*time.Minute) {
		t.Error("the signature of the request does not verify")
	}
	if VerifySignature(secret, ts, append([]byte(" "), r.Body...), sig, clock.Now(), 5*time.Minute) ||
		VerifySignature("another-secret-another-secret", ts, r.Body, sig, clock.Now(), 5*time.Minute) ||
		VerifySignature(secret, ts, r.Body, sig, clock.Now().Add(10*time.Minute), 5*time.Minute) {
		t.Error("a changed body, another secret or a replay verifies")
	}
	if strings.Contains(string(r.Body), secret) {
		t.Error("the body contains the secret")
	}
	var body webhookBody
	if err := json.Unmarshal(r.Body, &body); err != nil || body.Event == nil || body.Event.Incident == nil || body.Event.Incident.Category != "cdn_degradation" ||
		len(body.Event.Incident.AffectedCountries) != 2 || body.Text == "" || !body.CreatedAt.Equal(clock.Now()) {
		t.Errorf("body = %s (%v)", r.Body, err)
	}

	// CreateChannel generates a secret when none is given and shows it once.
	info, err := e.CreateChannel(context.Background(), ChannelInput{Name: "generated", Kind: KindWebhook, Config: ChannelConfig{URL: recv.URL}})
	if err != nil || len(info.Secret) != 64 || info.Target != strings.TrimPrefix(recv.URL, "http://") {
		t.Fatalf("generated secret: %+v, %v", info, err)
	}
	if again, _ := e.Channel(context.Background(), info.ID); again.Secret != "" || again.Verified {
		t.Errorf("the secret is readable later or the channel starts verified: %+v", again)
	}
}

func TestDiscordSlackAndMatrixChannels(t *testing.T) {
	pool := testdb.Postgres(t)
	clock := newClock()
	discord, slack, matrix := newReceiver(t), newReceiver(t), newReceiver(t)
	slack.answer(200, nil)
	matrix.answer(200, nil)
	e := newEngine(t, pool, clock, nil)
	chD := addChannel(t, e, nil, KindDiscord, ChannelConfig{URL: discord.URL + "/api/webhooks/123/discord-token"})
	chS := addChannel(t, e, nil, KindSlack, ChannelConfig{URL: slack.URL + "/services/T0/B0/slack-token"})
	chM := addChannel(t, e, nil, KindMatrix, ChannelConfig{Homeserver: matrix.URL, AccessToken: "syt_matrix_token", RoomID: "!room:example.org"})
	for _, ch := range []uuid.UUID{chD, chS, chM} {
		addRule(t, e, nil, ch, "", 0, "")
	}
	round(t, e)
	clock.Advance(time.Minute)
	addIncident(t, pool, clock, incidentRow{Title: "Loss <b>towards</b> @everyone & more"})
	if st := round(t, e); st.Sent != 3 {
		t.Fatalf("round: %+v", st)
	}

	d := discord.requests()[0]
	dbody := discord.last(t)
	if d.Method != "POST" || d.Path != "/api/webhooks/123/discord-token" || !strings.Contains(dbody["content"].(string), "New incident NP-2026-") ||
		len(dbody["allowed_mentions"].(map[string]any)["parse"].([]any)) != 0 {
		t.Errorf("discord: %s %s %v", d.Method, d.Path, dbody)
	}
	s := slack.requests()[0]
	if text := slack.last(t)["text"].(string); s.Path != "/services/T0/B0/slack-token" || !strings.Contains(text, "Loss &lt;b&gt;towards&lt;/b&gt; @everyone &amp; more") {
		t.Errorf("slack: %s %s", s.Path, text)
	}
	m := matrix.requests()[0]
	mbody := matrix.last(t)
	delivery := queryOne[string](t, pool, `SELECT id::text FROM notification_deliveries WHERE channel_id = $1`, chM)
	if m.Method != "PUT" || m.Path != "/_matrix/client/v3/rooms/!room:example.org/send/m.room.message/"+delivery ||
		m.Header.Get("Authorization") != "Bearer syt_matrix_token" || mbody["msgtype"] != "m.text" || mbody["format"] != "org.matrix.custom.html" ||
		!strings.Contains(mbody["body"].(string), "New incident") || !strings.HasPrefix(mbody["formatted_body"].(string), "<p><strong>") ||
		strings.Contains(mbody["formatted_body"].(string), "<b>towards") {
		t.Errorf("matrix: %s %s %v", m.Method, m.Path, mbody)
	}

	// A failed attempt is repeated with the same transaction id, so the homeserver can drop the duplicate.
	matrix.answer(502, nil)
	publish(t, e, problem("Matrix retry"))
	round(t, e)
	matrix.answer(200, nil)
	clock.Advance(time.Minute)
	round(t, e)
	reqs := matrix.requests()
	if len(reqs) != 3 || reqs[1].Path != reqs[2].Path {
		t.Errorf("retry used another transaction id: %d requests", len(reqs))
	}
	// Tokens stay out of the tables.
	if n := queryOne[int](t, pool, `SELECT count(*) FROM notification_deliveries WHERE payload::text ~ '(discord-token|slack-token|syt_matrix)' OR error ~ '(discord-token|slack-token|syt_matrix)'`); n != 0 {
		t.Errorf("%d deliveries contain a token", n)
	}
	if n := queryOne[int](t, pool, `SELECT count(*) FROM notification_channels WHERE encode(config_enc, 'escape') ~ '(discord-token|slack-token|syt_matrix|example\.org)'`); n != 0 {
		t.Errorf("%d channel configurations are readable in the table", n)
	}
}

func TestEmailChannel(t *testing.T) {
	pool := testdb.Postgres(t)
	clock, srv := newClock(), newSMTPServer(t)
	smtpOptions := func(o *Options) {
		o.SMTP = SMTPOptions{Addr: srv.addr(), From: "alerts@netpulse.example", Username: "mailer", Password: "smtp-pass-123", TLSConfig: tlsRoots(srv)}
		o.VerifyURL = "https://netpulse.example/portal/notifications/verify?channel=%s&code=%s"
	}
	e := newEngine(t, pool, clock, smtpOptions)
	ctx := context.Background()
	alice := addUser(t, pool, "alice@example.org", "de")

	// A platform email channel is verified by a test message that the mail server accepts.
	platform, err := e.CreateChannel(ctx, ChannelInput{Name: "Operations", Kind: KindEmail, Config: ChannelConfig{To: "Ops Team <ops@example.org>"}})
	if err != nil || platform.Verification != "test" || platform.Target != "ops@example.org" {
		t.Fatalf("platform channel: %+v, %v", platform, err)
	}
	if how, err := e.Verify(ctx, platform.ID); err != nil || how != "test" {
		t.Fatalf("verify: %s, %v", how, err)
	}
	msg := srv.received()[0]
	hdr, text, html := parseMail(t, msg.Data)
	if !msg.TLS || msg.Auth != "mailer\x00smtp-pass-123" || msg.From != "alerts@netpulse.example" || msg.To != "ops@example.org" {
		t.Errorf("envelope: %+v", msg)
	}
	if hdr.Get("Subject") != "[NetPulse] Test message" || hdr.Get("To") != "<ops@example.org>" || hdr.Get("From") != `"NetPulse" <alerts@netpulse.example>` ||
		hdr.Get("Auto-Submitted") != "auto-generated" || !strings.HasSuffix(hdr.Get("Message-Id"), "@netpulse.example>") ||
		!strings.Contains(text, "This is a test message for this channel.") || !strings.Contains(html, "<strong>Test message</strong>") {
		t.Errorf("test mail: %v\n%s\n%s", hdr, text, html)
	}
	if info, _ := e.Channel(ctx, platform.ID); !info.Verified || info.LastSuccessAt == nil {
		t.Errorf("platform channel after the test: %+v", info)
	}

	// The email channel of a user must be confirmed with a code. Until then nothing is sent to it.
	mine, err := e.CreateChannel(ctx, ChannelInput{OwnerUserID: &alice, Name: "Mail", Kind: KindEmail, Config: ChannelConfig{To: "alice@example.org"}})
	if err != nil || mine.Verification != "code" {
		t.Fatalf("user channel: %+v, %v", mine, err)
	}
	addRule(t, e, &alice, mine.ID, "", 0, "")
	addRule(t, e, nil, platform.ID, "", 0, "")
	round(t, e)
	if err := e.SendTest(ctx, mine.ID); !errors.Is(err, ErrNotVerified) {
		t.Errorf("test message to an unconfirmed address: %v", err)
	}
	clock.Advance(time.Minute)
	addIncident(t, pool, clock, incidentRow{Title: "Größere Störung im Netz"})
	round(t, e)
	if got := deliveries(t, pool, mine.ID); got != "" {
		t.Errorf("unconfirmed channel got %s", got)
	}
	if how, err := e.Verify(ctx, mine.ID); err != nil || how != "code" {
		t.Fatalf("verify: %s, %v", how, err)
	}
	all := srv.received()
	hdr, text, _ = parseMail(t, all[len(all)-1].Data)
	code := regexp.MustCompile(`\b\d{8}\b`).FindString(text)
	if decodeHeader(hdr.Get("Subject")) != "[NetPulse] Adresse bestätigen" {
		t.Errorf("subject = %q", hdr.Get("Subject"))
	}
	if code == "" || !strings.Contains(text, "https://netpulse.example/portal/notifications/verify?channel="+mine.ID.String()+"&code="+code) {
		t.Fatalf("verification mail without code or link:\n%s", text)
	}
	// Neither the code nor the address is readable in the table.
	sealed := queryOne[[]byte](t, pool, `SELECT config_enc FROM notification_channels WHERE id = $1`, mine.ID)
	if bytes.Contains(sealed, []byte(code)) || bytes.Contains(sealed, []byte("alice@")) {
		t.Error("code or address readable in config_enc")
	}
	if _, err := e.Verify(ctx, mine.ID); !errors.Is(err, ErrTooManyRequests) {
		t.Errorf("second code within a minute: %v", err)
	}
	if err := e.ConfirmChannel(ctx, mine.ID, "00000000"); !errors.Is(err, ErrVerification) {
		t.Errorf("wrong code: %v", err)
	}
	if info, _ := e.Channel(ctx, mine.ID); info.Verified {
		t.Fatal("verified by a wrong code")
	}
	if err := e.ConfirmChannel(ctx, mine.ID, " "+code+" "); err != nil {
		t.Fatalf("right code: %v", err)
	}
	if err := e.ConfirmChannel(ctx, mine.ID, "whatever"); err != nil {
		t.Errorf("confirming a verified channel again: %v", err)
	}

	// Now the channel is used: German, both parts, the public link.
	clock.Advance(time.Minute)
	addIncident(t, pool, clock, incidentRow{Title: "Zweite Störung"})
	if st := round(t, e); st.Sent != 2 {
		t.Fatalf("round: %+v", st)
	}
	var mail smtpMessage
	for _, m := range srv.received() {
		if m.To == "alice@example.org" {
			mail = m
		}
	}
	hdr, text, html = parseMail(t, mail.Data)
	if subject := decodeHeader(hdr.Get("Subject")); !strings.HasPrefix(subject, "[NetPulse] Neue Störung NP-2026-") || !strings.HasSuffix(subject, ": Zweite Störung") {
		t.Errorf("subject = %q", subject)
	}
	if !strings.Contains(text, "Schweregrad: mittel") || !strings.Contains(text, "Details: https://netpulse.example/incidents/NP-2026-") ||
		!strings.Contains(html, "<td>Schweregrad</td><td>mittel</td>") || !strings.Contains(html, `<a href="https://netpulse.example/incidents/NP-2026-`) {
		t.Errorf("mail:\n%s\n%s", text, html)
	}

	// Five wrong codes lock the code, also for the right one. A new code can be requested.
	second, _ := e.CreateChannel(ctx, ChannelInput{OwnerUserID: &alice, Name: "Second", Kind: KindEmail, Config: ChannelConfig{To: "alice2@example.org"}})
	if _, err := e.Verify(ctx, second.ID); err != nil {
		t.Fatal(err)
	}
	all = srv.received()
	_, text, _ = parseMail(t, all[len(all)-1].Data)
	code = regexp.MustCompile(`\b\d{8}\b`).FindString(text)
	for i := 0; i < verifyMaxAttempts; i++ {
		_ = e.ConfirmChannel(ctx, second.ID, "11111111")
	}
	if err := e.ConfirmChannel(ctx, second.ID, code); !errors.Is(err, ErrVerification) {
		t.Errorf("right code after five wrong ones: %v", err)
	}
	// An expired code is refused.
	clock.Advance(2 * time.Minute)
	if _, err := e.Verify(ctx, second.ID); err != nil {
		t.Fatal(err)
	}
	all = srv.received()
	_, text, _ = parseMail(t, all[len(all)-1].Data)
	code = regexp.MustCompile(`\b\d{8}\b`).FindString(text)
	clock.Advance(25 * time.Hour)
	if err := e.ConfirmChannel(ctx, second.ID, code); !errors.Is(err, ErrVerification) {
		t.Errorf("expired code: %v", err)
	}

	// The mail server refuses the recipient: a permanent failure, recorded with the reply code and nothing else.
	srv.mu.Lock()
	srv.rcptCode = 550
	srv.mu.Unlock()
	publish(t, e, problem("Mailbox is gone"))
	if st := round(t, e); st.Failed != 1 {
		t.Errorf("550: %+v", st)
	}
	if got := queryOne[string](t, pool, `SELECT status || '|' || attempts || '|' || error FROM notification_deliveries WHERE channel_id = $1 AND event_type = 'platform.problem'`, platform.ID); got != "failed|1|mail server refused rcpt to: 550" {
		t.Errorf("550: %s", got)
	}
	if n := queryOne[int](t, pool, `SELECT count(*) FROM notification_deliveries WHERE error LIKE '%@%' OR error LIKE '%secret-recipient%' OR error LIKE '%smtp-pass%'`); n != 0 {
		t.Errorf("%d errors quote the mail server or the password", n)
	}

	// Without STARTTLS nothing is sent, unless the development option says so.
	srv.mu.Lock()
	srv.rcptCode, srv.noStartTLS = 250, true
	srv.mu.Unlock()
	before := len(srv.received())
	if err := e.SendTest(ctx, platform.ID); err == nil || !strings.Contains(err.Error(), "does not offer STARTTLS") || len(srv.received()) != before {
		t.Errorf("plaintext session: %v", err)
	}
	plain := newEngine(t, pool, clock, func(o *Options) {
		smtpOptions(o)
		o.SMTP.AllowPlaintext, o.SMTP.Username, o.SMTP.Password = true, "", ""
	})
	if err := plain.SendTest(ctx, platform.ID); err != nil || len(srv.received()) != before+1 {
		t.Errorf("plaintext with the development option: %v", err)
	}
	// No mail server configured.
	none := newEngine(t, pool, clock, nil)
	if err := none.SendTest(ctx, platform.ID); err == nil || !strings.Contains(err.Error(), "no mail server configured") {
		t.Errorf("no mail server: %v", err)
	}
}

func TestVerificationByTestMessage(t *testing.T) {
	pool := testdb.Postgres(t)
	clock, recv := newClock(), newReceiver(t)
	e := newEngine(t, pool, clock, nil)
	ctx := context.Background()
	bob := addUser(t, pool, "bob@example.org", "en")
	info, err := e.CreateChannel(ctx, ChannelInput{OwnerUserID: &bob, Name: "Hook", Kind: KindWebhook, Config: ChannelConfig{URL: recv.URL + "/in"}})
	if err != nil || info.Verification != "test" || info.Verified {
		t.Fatalf("create: %+v, %v", info, err)
	}
	// The endpoint refuses the test message: the channel stays unverified and says why.
	recv.answer(403, nil)
	if _, err := e.Verify(ctx, info.ID); err == nil || !strings.Contains(err.Error(), "http status 403") {
		t.Errorf("verify against a refusing endpoint: %v", err)
	}
	if got, _ := e.Channel(ctx, info.ID); got.Verified || got.LastError != "http status 403" {
		t.Errorf("after the refused test: %+v", got)
	}
	recv.answer(200, nil)
	if how, err := e.Verify(ctx, info.ID); err != nil || how != "test" {
		t.Fatalf("verify: %s, %v", how, err)
	}
	body := recv.last(t)
	if body["type"] != "test" || body["subject"] != "[NetPulse] Test message" || body["event"] != nil {
		t.Errorf("test message = %v", body)
	}
	got, _ := e.Channel(ctx, info.ID)
	if !got.Verified || got.LastError != "" || got.LastSuccessAt == nil {
		t.Errorf("after the accepted test: %+v", got)
	}
	// A new configuration must be verified again. An empty secret keeps the old one.
	other := newReceiver(t)
	updated, err := e.UpdateChannelConfig(ctx, info.ID, ChannelConfig{URL: other.URL + "/new"})
	if err != nil || updated.Verified || updated.Target != strings.TrimPrefix(other.URL, "http://") {
		t.Fatalf("update: %+v, %v", updated, err)
	}
	if _, err := e.Verify(ctx, info.ID); err != nil {
		t.Fatal(err)
	}
	r := other.requests()[0]
	if !VerifySignature(info.Secret, r.Header.Get("X-NetPulse-Timestamp"), r.Body, r.Header.Get("X-NetPulse-Signature"), clock.Now(), time.Minute) {
		t.Error("the secret changed although none was given")
	}
	if _, err := e.Channel(ctx, uuid.New()); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown channel: %v", err)
	}
}

// The guard itself is tested in safedial. These tests check that every way
// into the engine goes through it.
func TestChannelURLsAreChecked(t *testing.T) {
	pool := testdb.Postgres(t)
	alice := addUser(t, pool, "alice@example.org", "en")
	strict := func(mod func(*Options)) *Engine {
		e, err := New(Deps{Pool: pool, Logger: quietLogger(), Clock: newClock(), Sealer: testSealer(t)}, Options{MatrixHomeservers: nil})
		if err != nil {
			t.Fatal(err)
		}
		if mod != nil {
			mod(&e.o)
		}
		return e
	}
	e := strict(nil)
	secret := "0123456789abcdef"
	cases := []struct {
		name  string
		kind  string
		owner *uuid.UUID
		cfg   ChannelConfig
		ok    bool
	}{
		{"https webhook", KindWebhook, &alice, ChannelConfig{URL: "https://hooks.example.org/in?token=abc", Secret: secret}, true},
		{"http webhook", KindWebhook, &alice, ChannelConfig{URL: "http://hooks.example.org/in", Secret: secret}, false},
		{"other scheme", KindWebhook, &alice, ChannelConfig{URL: "ftp://hooks.example.org/in", Secret: secret}, false},
		{"loopback", KindWebhook, &alice, ChannelConfig{URL: "https://127.0.0.1/in", Secret: secret}, false},
		{"loopback in another notation", KindWebhook, &alice, ChannelConfig{URL: "https://127.1/in", Secret: secret}, true}, // a host name for the parser: refused when it resolves, see the next test
		{"localhost", KindWebhook, &alice, ChannelConfig{URL: "https://localhost/in", Secret: secret}, false},
		{"private 10/8", KindWebhook, &alice, ChannelConfig{URL: "https://10.1.2.3/in", Secret: secret}, false},
		{"private 192.168/16", KindWebhook, &alice, ChannelConfig{URL: "https://192.168.1.10:8443/in", Secret: secret}, false},
		{"carrier grade nat", KindWebhook, &alice, ChannelConfig{URL: "https://100.64.0.1/in", Secret: secret}, false},
		{"link local metadata", KindWebhook, &alice, ChannelConfig{URL: "https://169.254.169.254/latest/meta-data", Secret: secret}, false},
		{"ipv6 loopback", KindWebhook, &alice, ChannelConfig{URL: "https://[::1]/in", Secret: secret}, false},
		{"ipv6 unique local", KindWebhook, &alice, ChannelConfig{URL: "https://[fd00::1]/in", Secret: secret}, false},
		{"ipv4 mapped ipv6", KindWebhook, &alice, ChannelConfig{URL: "https://[::ffff:192.168.1.1]/in", Secret: secret}, false},
		{"ipv4 mapped metadata", KindWebhook, &alice, ChannelConfig{URL: "https://[::ffff:169.254.169.254]/in", Secret: secret}, false},
		{"credentials in the url", KindWebhook, &alice, ChannelConfig{URL: "https://user:pw@hooks.example.org/in", Secret: secret}, false},
		{"fragment", KindWebhook, &alice, ChannelConfig{URL: "https://hooks.example.org/in#x", Secret: secret}, false},
		{"platform channels are checked too", KindWebhook, nil, ChannelConfig{URL: "https://10.0.0.5/in", Secret: secret}, false},
		{"short secret", KindWebhook, &alice, ChannelConfig{URL: "https://hooks.example.org/in", Secret: "short"}, false},

		{"discord", KindDiscord, &alice, ChannelConfig{URL: "https://discord.com/api/webhooks/1/abc"}, true},
		{"discord old host", KindDiscord, &alice, ChannelConfig{URL: "https://discordapp.com/api/webhooks/1/abc"}, true},
		{"discord url on another host", KindDiscord, &alice, ChannelConfig{URL: "https://hooks.example.org/api/webhooks/1/abc"}, false},
		{"discord look-alike host", KindDiscord, &alice, ChannelConfig{URL: "https://discord.com.example.org/api/webhooks/1/abc"}, false},
		{"discord other path", KindDiscord, &alice, ChannelConfig{URL: "https://discord.com/api/users/@me"}, false},
		{"discord http", KindDiscord, &alice, ChannelConfig{URL: "http://discord.com/api/webhooks/1/abc"}, false},
		{"discord for the platform is not freer", KindDiscord, nil, ChannelConfig{URL: "https://hooks.example.org/api/webhooks/1/abc"}, false},
		{"slack", KindSlack, &alice, ChannelConfig{URL: "https://hooks.slack.com/services/T0/B0/abc"}, true},
		{"slack other host", KindSlack, &alice, ChannelConfig{URL: "https://slack.com/services/T0/B0/abc"}, false},
		{"slack other path", KindSlack, &alice, ChannelConfig{URL: "https://hooks.slack.com/other"}, false},

		{"matrix.org", KindMatrix, &alice, ChannelConfig{Homeserver: "https://matrix.org", AccessToken: "t", RoomID: "!a:matrix.org"}, true},
		{"matrix homeserver of a user", KindMatrix, &alice, ChannelConfig{Homeserver: "https://matrix.example.org", AccessToken: "t", RoomID: "!a:example.org"}, false},
		{"matrix homeserver of the platform", KindMatrix, nil, ChannelConfig{Homeserver: "https://matrix.example.org", AccessToken: "t", RoomID: "!a:example.org"}, true},
		{"matrix private homeserver of the platform", KindMatrix, nil, ChannelConfig{Homeserver: "https://192.168.1.5", AccessToken: "t", RoomID: "!a:example.org"}, false},
		{"matrix room alias", KindMatrix, &alice, ChannelConfig{Homeserver: "https://matrix.org", AccessToken: "t", RoomID: "#room:matrix.org"}, false},
		{"matrix without token", KindMatrix, &alice, ChannelConfig{Homeserver: "https://matrix.org", RoomID: "!a:matrix.org"}, false},

		{"email", KindEmail, &alice, ChannelConfig{To: "alice@example.org"}, true},
		{"email with a header", KindEmail, &alice, ChannelConfig{To: "alice@example.org\r\nBcc: other@example.org"}, false},
		{"no email address", KindEmail, &alice, ChannelConfig{To: "alice"}, false},
		{"unknown kind", "pager", &alice, ChannelConfig{URL: "https://hooks.example.org/in"}, false},
	}
	for _, c := range cases {
		_, err := e.CreateChannel(context.Background(), ChannelInput{OwnerUserID: c.owner, Name: c.name, Kind: c.kind, Config: c.cfg})
		if c.ok && err != nil {
			t.Errorf("%s: refused: %v", c.name, err)
		}
		if !c.ok && !errors.Is(err, ErrInvalidChannel) {
			t.Errorf("%s: accepted (%v)", c.name, err)
		}
	}
	// A homeserver that the administrator listed is open to users.
	listed := strict(func(o *Options) { o.MatrixHomeservers = []string{"matrix.example.org"} })
	if _, err := listed.CreateChannel(context.Background(), ChannelInput{OwnerUserID: &alice, Name: "m", Kind: KindMatrix,
		Config: ChannelConfig{Homeserver: "https://matrix.example.org", AccessToken: "t", RoomID: "!a:example.org"}}); err != nil {
		t.Errorf("listed homeserver refused: %v", err)
	}
	if n := queryOne[int](t, pool, `SELECT count(*) FROM notification_channels WHERE verified_at IS NOT NULL`); n != 0 {
		t.Errorf("%d channels are verified without verification", n)
	}
}

// A name that passes the URL check and then resolves to an internal address
// is stopped when the connection is made. The local server stands for the
// internal service that must not be reached.
func TestDeliveryToAnInternalAddressIsRefused(t *testing.T) {
	pool := testdb.Postgres(t)
	clock, inner := newClock(), newReceiver(t)
	port := inner.URL[strings.LastIndex(inner.URL, ":"):]
	lookups := 0
	e := newEngine(t, pool, clock, func(o *Options) {
		o.AllowPrivateAddresses = false // http stays allowed so the test needs no certificate
		o.Lookup = func(_ context.Context, host string) ([]netip.Addr, error) {
			lookups++
			return []netip.Addr{netip.MustParseAddr("127.0.0.1"), netip.MustParseAddr("::ffff:127.0.0.1")}, nil
		}
	})
	for i, host := range []string{"internal.example.org", "127.1"} {
		ch := addChannel(t, e, nil, KindWebhook, ChannelConfig{URL: "http://" + host + port + "/admin"})
		addRule(t, e, nil, ch, "", 0, "")
		publish(t, e, problem("Probe "+host))
		st := round(t, e)
		if i == 0 && st.Failed != 1 {
			t.Errorf("%s: %+v", host, st)
		}
		if got := queryOne[string](t, pool, `SELECT status || '|' || attempts || '|' || error FROM notification_deliveries WHERE channel_id = $1`, ch); got != "failed|1|address refused by the address guard" {
			t.Errorf("%s: %s", host, got)
		}
	}
	// The test message of the verification takes the same road.
	info, err := e.CreateChannel(context.Background(), ChannelInput{Name: "x", Kind: KindWebhook, Config: ChannelConfig{URL: "http://internal.example.org" + port + "/admin"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Verify(context.Background(), info.ID); err == nil || !strings.Contains(err.Error(), "address refused") {
		t.Errorf("verification of an internal address: %v", err)
	}
	if inner.count() != 0 || lookups == 0 {
		t.Errorf("the internal server got %d requests (%d lookups)", inner.count(), lookups)
	}
}

func TestIncidentFeed(t *testing.T) {
	pool := testdb.Postgres(t)
	clock := newClock()
	e := newEngine(t, pool, clock, nil)
	ctx := context.Background()
	empty, err := e.IncidentFeed(ctx, "https://netpulse.example/feed.atom", 0)
	if err != nil || !strings.Contains(string(empty), "<updated>2026-12-03T12:10:00Z</updated>") || strings.Contains(string(empty), "<entry>") {
		t.Fatalf("empty feed: %s, %v", empty, err)
	}

	a := addIncident(t, pool, clock, incidentRow{Title: "First <public> & visible"})
	clock.Advance(time.Minute)
	addIncident(t, pool, clock, incidentRow{Title: "Internal only", Visibility: "internal"})
	addIncident(t, pool, clock, incidentRow{Title: "A false alarm", Status: "false_positive"})
	clock.Advance(time.Minute)
	b := addIncident(t, pool, clock, incidentRow{Title: "Second public"})
	clock.Advance(time.Minute)
	setIncident(t, pool, clock, a, "status", "resolved")
	addNode(t, pool, "DE-FRA-DC-001", "Rack 4", nil, "platform")

	raw, err := e.IncidentFeed(ctx, "https://netpulse.example/feed.atom", 0)
	if err != nil {
		t.Fatal(err)
	}
	var feed struct {
		XMLName xml.Name `xml:"http://www.w3.org/2005/Atom feed"`
		Title   string   `xml:"title"`
		ID      string   `xml:"id"`
		Updated string   `xml:"updated"`
		Links   []struct {
			Rel  string `xml:"rel,attr"`
			Href string `xml:"href,attr"`
		} `xml:"link"`
		Entries []struct {
			Title     string `xml:"title"`
			ID        string `xml:"id"`
			Updated   string `xml:"updated"`
			Published string `xml:"published"`
			Summary   string `xml:"summary"`
			Link      struct {
				Href string `xml:"href,attr"`
			} `xml:"link"`
			Category struct {
				Term string `xml:"term,attr"`
			} `xml:"category"`
		} `xml:"entry"`
	}
	if err := xml.Unmarshal(raw, &feed); err != nil {
		t.Fatalf("feed is not XML: %v\n%s", err, raw)
	}
	if !strings.HasPrefix(string(raw), `<?xml version="1.0" encoding="UTF-8"?>`) || feed.Title != "NetPulse incidents" || feed.ID != "https://netpulse.example/feed.atom" ||
		feed.Updated != "2026-12-03T12:13:00Z" || len(feed.Links) != 2 || feed.Links[0].Rel != "self" {
		t.Errorf("feed head: %+v", feed)
	}
	if len(feed.Entries) != 2 {
		t.Fatalf("%d entries, want the two public incidents:\n%s", len(feed.Entries), raw)
	}
	first, second := feed.Entries[0], feed.Entries[1]
	idA := queryOne[string](t, pool, `SELECT public_id FROM incidents WHERE id = $1`, a)
	if first.Title != idA+": First <public> & visible" || first.ID != "urn:uuid:"+a.String() || first.Updated != "2026-12-03T12:13:00Z" ||
		first.Published != "2026-12-03T12:10:00Z" || first.Link.Href != "https://netpulse.example/incidents/"+idA || first.Category.Term != "cdn_degradation" ||
		!strings.HasPrefix(first.Summary, "Status: resolved. Severity: moderate. Started: 2026-12-03 12:10 UTC. Resolved: 2026-12-03 12:13 UTC. Countries: DE, NL. Providers: example-cdn.") {
		t.Errorf("first entry: %+v", first)
	}
	if second.ID != "urn:uuid:"+b.String() || !strings.Contains(second.Summary, "Status: investigating.") {
		t.Errorf("second entry: %+v", second)
	}
	for _, s := range []string{"Internal only", "A false alarm", "DE-FRA-DC", "203.0.113", "Rack 4"} {
		if strings.Contains(string(raw), s) {
			t.Errorf("feed contains %q", s)
		}
	}
	one, err := RenderIncidentFeed(ctx, pool, FeedOptions{SiteURL: "https://netpulse.example/", Limit: 1})
	if err != nil || strings.Count(string(one), "<entry>") != 1 || !strings.Contains(string(one), "<title>Incidents</title>") {
		t.Errorf("limit 1: %v\n%s", err, one)
	}
	if _, err := RenderIncidentFeed(ctx, pool, FeedOptions{IncidentURL: "https://x.example/no-placeholder"}); err == nil {
		t.Error("incident url without placeholder accepted")
	}
}
