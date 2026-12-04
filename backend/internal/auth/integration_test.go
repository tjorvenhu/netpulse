package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pquerna/otp/totp"

	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) Add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

type captureMailer struct {
	mu   sync.Mutex
	sent []Message
}

func (m *captureMailer) Send(_ context.Context, msg Message) error {
	m.mu.Lock()
	m.sent = append(m.sent, msg)
	m.mu.Unlock()
	return nil
}

func (m *captureMailer) last(t *testing.T, s *Service) Message {
	t.Helper()
	s.Flush()
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.sent) == 0 {
		t.Fatal("no mail was sent")
	}
	return m.sent[len(m.sent)-1]
}

var tokenInMail = regexp.MustCompile(`\?token=([A-Za-z0-9_-]+)`)

func (m *captureMailer) token(t *testing.T, s *Service) string {
	t.Helper()
	match := tokenInMail.FindStringSubmatch(m.last(t, s).Text)
	if match == nil {
		t.Fatal("mail carries no token link")
	}
	return match[1]
}

type env struct {
	s     *Service
	pool  *pgxpool.Pool
	clock *fakeClock
	mail  *captureMailer
	log   *bytes.Buffer
}

var fastArgon = Argon2Params{MemoryKiB: 64, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}

func newEnv(t *testing.T, mod func(*Options)) *env {
	t.Helper()
	pool := testdb.Postgres(t)
	e := &env{pool: pool, clock: &fakeClock{t: time.Now().UTC().Truncate(time.Second)}, mail: &captureMailer{}, log: &bytes.Buffer{}}
	opt := Options{PublicURL: "https://netpulse.example", AdminURL: "https://ops.netpulse.example", BrandName: "NetPulse",
		SecretKey: bytes.Repeat([]byte{7}, 32), PublicRegistration: true, Argon2: fastArgon}
	if mod != nil {
		mod(&opt)
	}
	s, err := New(Deps{Pool: pool, Logger: slog.New(slog.NewJSONHandler(e.log, nil)), Clock: e.clock.Now, Mailer: e.mail, Options: opt})
	if err != nil {
		t.Fatal(err)
	}
	e.s = s
	return e
}

func (e *env) user(t *testing.T, email string, role Role) uuid.UUID {
	t.Helper()
	id, err := e.s.CreateUser(context.Background(), e.pool, CreateUserInput{Email: email, Password: "a good password", Role: role, EmailVerified: true})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func (e *env) login(t *testing.T, email, password, scope string) (*LoginResult, error) {
	t.Helper()
	return e.s.Login(context.Background(), LoginInput{Email: email, Password: password, Scope: scope,
		IP: netip.MustParseAddr("198.51.100.20"), UserAgent: "test", RateKey: uuid.NewString()})
}

func (e *env) auditCount(t *testing.T, action string) int {
	t.Helper()
	var n int
	if err := e.pool.QueryRow(context.Background(), `SELECT count(*) FROM audit_logs WHERE action = $1`, action).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func code(err error) string {
	var he *httpx.Error
	if errors.As(err, &he) {
		return he.Code
	}
	if err != nil {
		return "other: " + err.Error()
	}
	return ""
}

func TestLoginLockoutAndNoEnumeration(t *testing.T) {
	e := newEnv(t, func(o *Options) { o.MaxFailedLogins = 3 })
	ctx := context.Background()
	e.user(t, "alice@example.org", RoleContributor)

	_, errUnknown := e.login(t, "nobody@example.org", "whatever password", ScopeWeb)
	_, errWrong := e.login(t, "alice@example.org", "wrong password", ScopeWeb)
	if code(errUnknown) != "unauthenticated" || errUnknown.Error() != errWrong.Error() {
		t.Fatalf("unknown account and wrong password must give the same answer: %v / %v", errUnknown, errWrong)
	}
	// Two more failures lock the account. The correct password is then refused
	// with the very same answer.
	e.login(t, "alice@example.org", "wrong password", ScopeWeb)
	e.login(t, "alice@example.org", "wrong password", ScopeWeb)
	_, errLocked := e.login(t, "alice@example.org", "a good password", ScopeWeb)
	if errLocked == nil || errLocked.Error() != errWrong.Error() {
		t.Fatalf("locked account: %v", errLocked)
	}
	var lockedUntil *time.Time
	if err := e.pool.QueryRow(ctx, `SELECT locked_until FROM users WHERE email = 'alice@example.org'`).Scan(&lockedUntil); err != nil || lockedUntil == nil {
		t.Fatalf("locked_until not set: %v", err)
	}
	e.clock.Add(16 * time.Minute)
	res, err := e.login(t, "Alice@Example.org ", "a good password", ScopeWeb)
	if err != nil {
		t.Fatalf("login after the lock expired: %v", err)
	}
	if res.Identity.MFAVerified || res.Identity.Role != RoleContributor {
		t.Fatalf("identity: %+v", res.Identity)
	}
	if e.auditCount(t, "auth.login_failed") != 5 || e.auditCount(t, "auth.login") != 1 {
		t.Fatalf("audit rows: failed=%d ok=%d", e.auditCount(t, "auth.login_failed"), e.auditCount(t, "auth.login"))
	}
	// The stored hash was upgraded? No: fastArgon is the configured cost here.
	// But a contributor must not get into the admin scope.
	if _, err := e.login(t, "alice@example.org", "a good password", ScopeAdmin); code(err) != "forbidden" {
		t.Fatalf("contributor in admin scope: %v", err)
	}

	// Per-address throttle.
	in := LoginInput{Email: "nobody@example.org", Password: "x", Scope: ScopeWeb, RateKey: "203.0.113.5"}
	var last error
	for i := 0; i < 11; i++ {
		_, last = e.s.Login(ctx, in)
	}
	if code(last) != "rate_limited" {
		t.Fatalf("eleventh attempt from one address: %v", last)
	}
}

func TestPasswordRehashOnLogin(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()
	id := e.user(t, "bob@example.org", RoleContributor)
	weak, _ := HashPassword("a good password", Argon2Params{MemoryKiB: 32, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32})
	if _, err := e.pool.Exec(ctx, `UPDATE users SET password_hash = $2 WHERE id = $1`, id, weak); err != nil {
		t.Fatal(err)
	}
	if _, err := e.login(t, "bob@example.org", "a good password", ScopeWeb); err != nil {
		t.Fatal(err)
	}
	var stored string
	e.pool.QueryRow(ctx, `SELECT password_hash FROM users WHERE id = $1`, id).Scan(&stored)
	if !strings.Contains(stored, "m=64,") {
		t.Fatalf("hash was not upgraded to the configured cost: %s", stored)
	}
}

func TestSessionLifecycle(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()
	e.user(t, "carol@example.org", RoleOperator)
	res, err := e.login(t, "carol@example.org", "a good password", ScopeAdmin)
	if err != nil {
		t.Fatal(err)
	}
	// Only the hash is stored.
	var n int
	e.pool.QueryRow(ctx, `SELECT count(*) FROM sessions WHERE token_hash = $1`, []byte(res.Token)).Scan(&n)
	if n != 0 {
		t.Fatal("the plain token is stored")
	}
	id, err := e.s.Authenticate(ctx, res.Token, ScopeAdmin)
	if err != nil || id.Email != "carol@example.org" || id.Scope != ScopeAdmin {
		t.Fatalf("authenticate: %+v %v", id, err)
	}
	if _, err := e.s.Authenticate(ctx, res.Token, ScopeWeb); code(err) != "unauthenticated" {
		t.Fatal("an admin session must not work in the web scope")
	}
	if _, err := e.s.Authenticate(ctx, res.Token+"x", ScopeAdmin); code(err) != "unauthenticated" {
		t.Fatal("a wrong token must not authenticate")
	}

	// Idle expiry (admin: 1 h).
	e.clock.Add(50 * time.Minute)
	if _, err := e.s.Authenticate(ctx, res.Token, ScopeAdmin); err != nil {
		t.Fatalf("active session expired early: %v", err)
	}
	e.clock.Add(61 * time.Minute)
	if _, err := e.s.Authenticate(ctx, res.Token, ScopeAdmin); code(err) != "unauthenticated" {
		t.Fatal("idle session must expire")
	}

	// Absolute expiry (admin: 12 h) even when used all the time.
	res, _ = e.login(t, "carol@example.org", "a good password", ScopeAdmin)
	for i := 0; i < 23; i++ {
		e.clock.Add(30 * time.Minute)
		if _, err := e.s.Authenticate(ctx, res.Token, ScopeAdmin); err != nil {
			t.Fatalf("after %d half hours: %v", i+1, err)
		}
	}
	e.clock.Add(31 * time.Minute)
	if _, err := e.s.Authenticate(ctx, res.Token, ScopeAdmin); code(err) != "unauthenticated" {
		t.Fatal("session must end at its absolute limit")
	}

	// List and revoke own sessions; a foreign session cannot be revoked.
	a, _ := e.login(t, "carol@example.org", "a good password", ScopeAdmin)
	b, _ := e.login(t, "carol@example.org", "a good password", ScopeAdmin)
	e.user(t, "dave@example.org", RoleOperator)
	d, _ := e.login(t, "dave@example.org", "a good password", ScopeAdmin)
	list, err := e.s.ListSessions(ctx, a.Identity)
	if err != nil || len(list) != 2 {
		t.Fatalf("sessions: %d %v", len(list), err)
	}
	if err := e.s.RevokeSession(ctx, d.Identity, b.Identity.SessionID); code(err) != "not_found" {
		t.Fatalf("revoking a foreign session: %v", err)
	}
	if err := e.s.RevokeSession(ctx, a.Identity, b.Identity.SessionID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.Authenticate(ctx, b.Token, ScopeAdmin); code(err) != "unauthenticated" {
		t.Fatal("revoked session still works")
	}
	if err := e.s.Logout(ctx, a.Identity, netip.Addr{}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.Authenticate(ctx, a.Token, ScopeAdmin); code(err) != "unauthenticated" {
		t.Fatal("session works after logout")
	}

	// A disabled account loses its sessions at once.
	if _, err := e.pool.Exec(ctx, `UPDATE users SET status = 'disabled' WHERE email = 'dave@example.org'`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.Authenticate(ctx, d.Token, ScopeAdmin); code(err) != "unauthenticated" {
		t.Fatal("disabled account still has a session")
	}
}

func TestTOTPFlow(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()
	uid := e.user(t, "erin@example.org", RoleAdministrator)
	res, _ := e.login(t, "erin@example.org", "a good password", ScopeAdmin)
	id := res.Identity
	if code(id.MFAProblem()) != "mfa_required" {
		t.Fatal("administrator without a factor must be held back")
	}
	setup, err := e.s.SetupTOTP(ctx, id, netip.Addr{})
	if err != nil || !strings.HasPrefix(setup.ProvisioningURI, "otpauth://totp/NetPulse:erin@example.org?") {
		t.Fatalf("setup: %+v %v", setup, err)
	}
	var enc []byte
	e.pool.QueryRow(ctx, `SELECT totp_secret_enc FROM users WHERE id = $1`, uid).Scan(&enc)
	if len(enc) == 0 || bytes.Contains(enc, []byte(setup.Secret)) {
		t.Fatal("the TOTP secret must be stored encrypted")
	}
	gen := func() string {
		c, _ := totp.GenerateCodeCustom(setup.Secret, e.clock.Now(), totpOpts)
		return c
	}
	if _, _, err := e.s.EnableTOTP(ctx, id, "000000", netip.Addr{}); code(err) != "validation" {
		t.Fatalf("wrong code on enable: %v", err)
	}
	oldToken := res.Token
	recovery, newToken, err := e.s.EnableTOTP(ctx, id, gen(), netip.Addr{})
	if err != nil || len(recovery) != 10 || newToken == oldToken {
		t.Fatalf("enable: %v %d", err, len(recovery))
	}
	if _, err := e.s.Authenticate(ctx, oldToken, ScopeAdmin); code(err) != "unauthenticated" {
		t.Fatal("the session token must rotate when the factor is enabled")
	}
	verified, err := e.s.Authenticate(ctx, newToken, ScopeAdmin)
	if err != nil || !verified.MFAVerified || verified.MFAProblem() != nil {
		t.Fatalf("session after enable: %+v %v", verified, err)
	}
	var hashes []string
	e.pool.QueryRow(ctx, `SELECT recovery_codes_hash FROM users WHERE id = $1`, uid).Scan(&hashes)
	for _, h := range hashes {
		for _, c := range recovery {
			if h == c {
				t.Fatal("recovery codes are stored in plain text")
			}
		}
	}
	if _, err := e.s.SetupTOTP(ctx, verified, netip.Addr{}); code(err) != "conflict" {
		t.Fatal("an enabled factor must not be replaceable through setup")
	}

	// New login: unverified until the code is presented.
	e.clock.Add(time.Minute)
	res2, _ := e.login(t, "erin@example.org", "a good password", ScopeAdmin)
	if code(res2.Identity.MFAProblem()) != "mfa_required" {
		t.Fatal("new session must need the factor")
	}
	c := gen()
	tok2, err := e.s.VerifyMFA(ctx, res2.Identity, c, netip.Addr{})
	if err != nil || tok2 == res2.Token {
		t.Fatalf("verify: %v", err)
	}
	// Replay of the same code in another session is refused.
	res3, _ := e.login(t, "erin@example.org", "a good password", ScopeAdmin)
	if _, err := e.s.VerifyMFA(ctx, res3.Identity, c, netip.Addr{}); code(err) != "validation" {
		t.Fatalf("replayed code: %v", err)
	}
	// A recovery code works once.
	if _, err := e.s.VerifyMFA(ctx, res3.Identity, strings.ToUpper(recovery[0]), netip.Addr{}); err != nil {
		t.Fatalf("recovery code: %v", err)
	}
	res4, _ := e.login(t, "erin@example.org", "a good password", ScopeAdmin)
	if _, err := e.s.VerifyMFA(ctx, res4.Identity, recovery[0], netip.Addr{}); code(err) != "validation" {
		t.Fatalf("recovery code used twice: %v", err)
	}
	// Guessing is throttled per account.
	var last error
	for i := 0; i < 8; i++ {
		_, last = e.s.VerifyMFA(ctx, res4.Identity, "000000", netip.Addr{})
	}
	if code(last) != "rate_limited" {
		t.Fatalf("code guessing: %v", last)
	}
	if e.auditCount(t, "auth.mfa_enabled") != 1 || e.auditCount(t, "auth.mfa_verified") != 2 || e.auditCount(t, "auth.mfa_failed") < 3 {
		t.Fatal("audit rows for MFA events are missing")
	}

	// Administrative reset removes the factor and ends the sessions.
	if err := e.s.ResetMFA(ctx, e.pool, uid); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.Authenticate(ctx, tok2, ScopeAdmin); code(err) != "unauthenticated" {
		t.Fatal("sessions must end when the factor is reset")
	}
}

// TestTOTPDisableAndRecoveryCodes: a contributor renews the recovery codes
// with a TOTP code only, turns the factor off with password and a recovery
// code (lost device), and an administrator may not turn it off at all.
func TestTOTPDisableAndRecoveryCodes(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()
	e.user(t, "finn@example.org", RoleContributor)
	res, _ := e.login(t, "finn@example.org", "a good password", ScopeWeb)
	id := res.Identity
	if _, err := e.s.RegenerateRecoveryCodes(ctx, id, "123456", nil, netip.Addr{}); code(err) != "conflict" {
		t.Fatalf("renew without a factor: %v", err)
	}
	setup, err := e.s.SetupTOTP(ctx, id, netip.Addr{})
	if err != nil {
		t.Fatal(err)
	}
	gen := func() string {
		c, _ := totp.GenerateCodeCustom(setup.Secret, e.clock.Now(), totpOpts)
		return c
	}
	first, _, err := e.s.EnableTOTP(ctx, id, gen(), netip.Addr{})
	if err != nil {
		t.Fatal(err)
	}

	// Renewing needs a fresh TOTP code. A recovery code or a used step is refused.
	if _, err := e.s.RegenerateRecoveryCodes(ctx, id, first[0], nil, netip.Addr{}); code(err) != "validation" {
		t.Fatalf("renew with a recovery code: %v", err)
	}
	if _, err := e.s.RegenerateRecoveryCodes(ctx, id, gen(), nil, netip.Addr{}); code(err) != "validation" {
		t.Fatalf("renew with the step used to enable: %v", err)
	}
	e.clock.Add(time.Minute)
	second, err := e.s.RegenerateRecoveryCodes(ctx, id, gen(), nil, netip.Addr{})
	if err != nil || len(second) != 10 || second[0] == first[0] {
		t.Fatalf("renew: %v %v", second, err)
	}
	other, _ := e.login(t, "finn@example.org", "a good password", ScopeWeb)
	if _, err := e.s.VerifyMFA(ctx, other.Identity, first[1], netip.Addr{}); code(err) != "validation" {
		t.Fatalf("an old recovery code must stop working: %v", err)
	}

	// Disable: wrong password, then wrong code, then a recovery code. The
	// attempts above used up the window of the per-account throttle.
	e.clock.Add(6 * time.Minute)
	if _, err := e.s.DisableTOTP(ctx, id, "not the password", second[0], netip.Addr{}); code(err) != "validation" {
		t.Fatalf("disable with a wrong password: %v", err)
	}
	if _, err := e.s.DisableTOTP(ctx, id, "a good password", "000000", netip.Addr{}); code(err) != "validation" {
		t.Fatalf("disable with a wrong code: %v", err)
	}
	token, err := e.s.DisableTOTP(ctx, id, "a good password", second[0], netip.Addr{})
	if err != nil || token == "" || id.MFAEnabled {
		t.Fatalf("disable: %v", err)
	}
	if _, err := e.s.Authenticate(ctx, other.Token, ScopeWeb); code(err) != "unauthenticated" {
		t.Fatal("other sessions must end when the factor is turned off")
	}
	after, err := e.s.Authenticate(ctx, token, ScopeWeb)
	if err != nil || after.MFAEnabled || after.MFAProblem() != nil {
		t.Fatalf("session after disable: %+v %v", after, err)
	}
	if _, err := e.s.SetupTOTP(ctx, after, netip.Addr{}); err != nil {
		t.Fatalf("a new factor can be set up after disabling: %v", err)
	}
	if e.auditCount(t, "auth.mfa_recovery_codes_renewed") != 1 || e.auditCount(t, "auth.mfa_disabled") != 1 {
		t.Fatal("audit rows are missing")
	}

	// Roles that require a factor cannot turn it off.
	e.user(t, "gwen@example.org", RoleAdministrator)
	adm, _ := e.login(t, "gwen@example.org", "a good password", ScopeWeb)
	if _, err := e.s.DisableTOTP(ctx, adm.Identity, "a good password", "000000", netip.Addr{}); code(err) != "conflict" {
		t.Fatalf("administrator disabling the factor: %v", err)
	}
}

func TestAPIKeys(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()
	uid := e.user(t, "frank@example.org", RoleContributor)
	other := e.user(t, "grace@example.org", RoleContributor)

	created, err := e.s.CreateAPIKey(ctx, e.pool, CreateAPIKeyInput{UserID: &uid, Name: "dashboard", RateLimitPerMin: 300})
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^np_[a-z2-7]{8}_[a-z2-7]{52}$`).MatchString(created.Key) || created.Prefix != strings.Split(created.Key, "_")[1] {
		t.Fatalf("key format: %s", created.Key)
	}
	var stored []byte
	e.pool.QueryRow(ctx, `SELECT key_hash FROM api_keys WHERE id = $1`, created.ID).Scan(&stored)
	if !bytes.Equal(stored, HashToken(created.Key)) || bytes.Contains(stored, []byte(created.Key)) {
		t.Fatal("only the hash of the key may be stored")
	}
	k, err := e.s.AuthenticateAPIKey(ctx, created.Key)
	if err != nil || k.RateLimitPerMin != 300 || !k.HasScope(KeyScopeRead) || k.HasScope(KeyScopeExplore) {
		t.Fatalf("authenticate: %+v %v", k, err)
	}
	var lastUsed *time.Time
	e.pool.QueryRow(ctx, `SELECT last_used_at FROM api_keys WHERE id = $1`, created.ID).Scan(&lastUsed)
	if lastUsed == nil {
		t.Fatal("last_used_at not recorded")
	}
	// Same prefix, wrong secret.
	forged := "np_" + created.Prefix + "_" + strings.Repeat("a", 52)
	for _, bad := range []string{forged, "np_x_y", "", "Bearer", created.Key + "a", strings.Replace(created.Key, "np_", "xx_", 1)} {
		if _, err := e.s.AuthenticateAPIKey(ctx, bad); code(err) != "unauthenticated" {
			t.Fatalf("key %q: %v", bad, err)
		}
	}
	for _, bad := range []CreateAPIKeyInput{
		{UserID: &uid, Name: ""}, {UserID: &uid, Name: "x", Scopes: []string{"admin"}}, {UserID: &uid, Name: "x", RateLimitPerMin: 1_000_000},
		{UserID: &uid, Name: "x", ExpiresAt: ptr(e.clock.Now().Add(-time.Hour))},
	} {
		if _, err := e.s.CreateAPIKey(ctx, e.pool, bad); code(err) != "validation" {
			t.Fatalf("input %+v: %v", bad, err)
		}
	}

	// Rotation: new key works, old one does not, attributes carry over.
	if _, err := e.s.RotateAPIKey(ctx, uuid.MustParse(created.ID), &other); code(err) != "not_found" {
		t.Fatalf("rotating a foreign key: %v", err)
	}
	rotated, err := e.s.RotateAPIKey(ctx, uuid.MustParse(created.ID), &uid)
	if err != nil || rotated.Key == created.Key || rotated.RateLimitPerMin != 300 || rotated.Name != "dashboard" {
		t.Fatalf("rotate: %+v %v", rotated, err)
	}
	if _, err := e.s.AuthenticateAPIKey(ctx, created.Key); code(err) != "unauthenticated" {
		t.Fatal("old key works after rotation")
	}
	if _, err := e.s.AuthenticateAPIKey(ctx, rotated.Key); err != nil {
		t.Fatal(err)
	}

	// Expiry.
	exp, _ := e.s.CreateAPIKey(ctx, e.pool, CreateAPIKeyInput{UserID: &uid, Name: "short", ExpiresAt: ptr(e.clock.Now().Add(time.Hour))})
	e.clock.Add(2 * time.Hour)
	if _, err := e.s.AuthenticateAPIKey(ctx, exp.Key); code(err) != "unauthenticated" {
		t.Fatal("expired key works")
	}
	if _, err := e.s.RotateAPIKey(ctx, uuid.MustParse(exp.ID), &uid); code(err) != "conflict" {
		t.Fatalf("rotating an expired key: %v", err)
	}
	var revokedAt *time.Time
	e.pool.QueryRow(ctx, `SELECT revoked_at FROM api_keys WHERE id = $1`, exp.ID).Scan(&revokedAt)
	if revokedAt != nil {
		t.Fatal("a refused rotation must not revoke the key")
	}
	// Ownership on revoke, and the list.
	if _, err := e.s.RevokeAPIKey(ctx, e.pool, uuid.MustParse(rotated.ID), &other); code(err) != "not_found" {
		t.Fatal("a foreign key must not be revocable")
	}
	if _, err := e.s.RevokeAPIKey(ctx, e.pool, uuid.MustParse(rotated.ID), &uid); err != nil {
		t.Fatal(err)
	}
	mine, _ := e.s.ListAPIKeys(ctx, &uid)
	theirs, _ := e.s.ListAPIKeys(ctx, &other)
	all, _ := e.s.ListAPIKeys(ctx, nil)
	if len(mine) != 3 || len(theirs) != 0 || len(all) != 3 {
		t.Fatalf("lists: %d %d %d", len(mine), len(theirs), len(all))
	}
	b, _ := json.Marshal(mine)
	if strings.Contains(string(b), "key_hash") || strings.Contains(string(b), rotated.Key) {
		t.Fatal("the key list leaks secrets")
	}
	// Per-account cap.
	for i := 0; i < 12; i++ {
		_, err = e.s.CreateAPIKey(ctx, e.pool, CreateAPIKeyInput{UserID: &other, Name: "k"})
	}
	if code(err) != "conflict" {
		t.Fatalf("key cap: %v", err)
	}
}

func ptr[T any](v T) *T { return &v }

func TestRegistrationVerificationAndReset(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()
	ip := netip.MustParseAddr("198.51.100.9")

	if err := e.s.Register(ctx, "Heidi@Example.org", "short", "", "", ip); code(err) != "validation" {
		t.Fatalf("weak password: %v", err)
	}
	if err := e.s.Register(ctx, "heidi@example.org", "a good password", "Heidi", "de", ip); err != nil {
		t.Fatal(err)
	}
	// No verification bypass: the account cannot sign in yet.
	if _, err := e.login(t, "heidi@example.org", "a good password", ScopeWeb); code(err) != "forbidden" {
		t.Fatalf("login before verification: %v", err)
	}
	mail := e.mail.last(t, e.s)
	if mail.To != "heidi@example.org" || !strings.Contains(mail.Text, "https://netpulse.example/account/verify-email?token=") {
		t.Fatalf("verification mail: %+v", mail)
	}
	token := e.mail.token(t, e.s)
	var n int
	e.pool.QueryRow(ctx, `SELECT count(*) FROM user_tokens WHERE token_hash = $1`, []byte(token)).Scan(&n)
	if n != 0 {
		t.Fatal("the plain token is stored")
	}

	// Registering the same address again answers the same and tells the owner.
	if err := e.s.Register(ctx, "heidi@example.org", "another password", "", "", ip); err != nil {
		t.Fatalf("duplicate registration must look like success: %v", err)
	}
	if m := e.mail.last(t, e.s); !strings.Contains(m.Subject, "sign-up attempt") || strings.Contains(m.Text, "token=") {
		t.Fatalf("notice mail: %+v", m)
	}
	e.pool.QueryRow(ctx, `SELECT count(*) FROM users WHERE email = 'heidi@example.org'`).Scan(&n)
	if n != 1 {
		t.Fatalf("%d accounts for one address", n)
	}

	if err := e.s.VerifyEmail(ctx, "not-the-token", ip); code(err) != "validation" {
		t.Fatalf("wrong token: %v", err)
	}
	if err := e.s.VerifyEmail(ctx, token, ip); err != nil {
		t.Fatal(err)
	}
	if err := e.s.VerifyEmail(ctx, token, ip); code(err) != "validation" {
		t.Fatal("a token must work only once")
	}
	res, err := e.login(t, "heidi@example.org", "a good password", ScopeWeb)
	if err != nil {
		t.Fatalf("login after verification: %v", err)
	}

	// Password reset: same answer for unknown addresses, token single use and expiring.
	before := len(e.mail.sent)
	if err := e.s.ForgotPassword(ctx, "nobody@example.org", ScopeWeb, ip); err != nil {
		t.Fatal(err)
	}
	e.s.Flush()
	if len(e.mail.sent) != before {
		t.Fatal("a mail was sent for an unknown address")
	}
	if err := e.s.ForgotPassword(ctx, "heidi@example.org", ScopeWeb, ip); err != nil {
		t.Fatal(err)
	}
	expired := e.mail.token(t, e.s)
	e.clock.Add(61 * time.Minute)
	if err := e.s.ResetPassword(ctx, expired, "brand new password", ip); code(err) != "validation" {
		t.Fatalf("expired reset token: %v", err)
	}
	e.s.ForgotPassword(ctx, "heidi@example.org", ScopeWeb, ip)
	first := e.mail.token(t, e.s)
	e.s.ForgotPassword(ctx, "heidi@example.org", ScopeWeb, ip)
	second := e.mail.token(t, e.s)
	if err := e.s.ResetPassword(ctx, first, "brand new password", ip); code(err) != "validation" {
		t.Fatal("a newer reset link must invalidate the older one")
	}
	if err := e.s.ResetPassword(ctx, second, "short", ip); code(err) != "validation" {
		t.Fatal("password policy applies to resets")
	}
	// The failed attempt rolled back, the token is still usable.
	if err := e.s.ResetPassword(ctx, second, "brand new password", ip); err != nil {
		t.Fatal(err)
	}
	if err := e.s.ResetPassword(ctx, second, "yet another password", ip); code(err) != "validation" {
		t.Fatal("reset token used twice")
	}
	if _, err := e.s.Authenticate(ctx, res.Token, ScopeWeb); code(err) != "unauthenticated" {
		t.Fatal("sessions must end on password reset")
	}
	if _, err := e.login(t, "heidi@example.org", "a good password", ScopeWeb); code(err) != "unauthenticated" {
		t.Fatal("old password works after reset")
	}
	res, err = e.login(t, "heidi@example.org", "brand new password", ScopeWeb)
	if err != nil {
		t.Fatal(err)
	}

	// Change password: wrong current password refused, sessions rotate.
	if _, err := e.s.ChangePassword(ctx, res.Identity, "wrong", "third good password", ip); code(err) != "validation" {
		t.Fatalf("wrong current password: %v", err)
	}
	other, _ := e.login(t, "heidi@example.org", "brand new password", ScopeWeb)
	tok, err := e.s.ChangePassword(ctx, res.Identity, "brand new password", "third good password", ip)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.Authenticate(ctx, tok, ScopeWeb); err != nil {
		t.Fatal(err)
	}
	for _, old := range []string{res.Token, other.Token} {
		if _, err := e.s.Authenticate(ctx, old, ScopeWeb); code(err) != "unauthenticated" {
			t.Fatal("old tokens must stop working after a password change")
		}
	}

	// Registration switched off.
	closed := newEnvOn(t, e, func(o *Options) { o.PublicRegistration = false })
	if err := closed.Register(ctx, "ivan@example.org", "a good password", "", "", ip); code(err) != "forbidden" {
		t.Fatalf("registration disabled: %v", err)
	}
	// No secret in the audit log.
	var details string
	e.pool.QueryRow(ctx, `SELECT string_agg(details::text, ' ') FROM audit_logs`).Scan(&details)
	for _, secret := range []string{"a good password", "brand new password", token, second} {
		if strings.Contains(details, secret) {
			t.Fatalf("audit log contains a secret: %q", secret)
		}
	}
}

// newEnvOn builds a second service on the database of e with other options.
func newEnvOn(t *testing.T, e *env, mod func(*Options)) *Service {
	t.Helper()
	opt := e.s.Options()
	mod(&opt)
	s, err := New(Deps{Pool: e.pool, Clock: e.clock.Now, Mailer: e.mail, Options: opt})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestBootstrapAdministrator(t *testing.T) {
	e := newEnv(t, func(o *Options) { o.BootstrapEmail = "root@netpulse.example" })
	ctx := context.Background()
	created, err := e.s.EnsureBootstrapAdmin(ctx)
	if err != nil || !created {
		t.Fatalf("bootstrap: %v %v", created, err)
	}
	if again, err := e.s.EnsureBootstrapAdmin(ctx); err != nil || again {
		t.Fatal("bootstrap must run only once")
	}
	var entry struct {
		Password string `json:"one_time_password"`
	}
	lines := strings.Split(strings.TrimSpace(e.log.String()), "\n")
	hits := 0
	for _, l := range lines {
		if strings.Contains(l, "one_time_password") {
			hits++
			json.Unmarshal([]byte(l), &entry)
		}
	}
	if hits != 1 || len(entry.Password) != 24 {
		t.Fatalf("the one-time password must be logged exactly once, got %d", hits)
	}
	res, err := e.login(t, "root@netpulse.example", entry.Password, ScopeAdmin)
	if err != nil {
		t.Fatal(err)
	}
	id := res.Identity
	if id.Role != RoleSuperAdmin || !id.MustChangePassword || !id.Info().PasswordChangeRequired {
		t.Fatalf("identity: %+v", id)
	}
	tok, err := e.s.ChangePassword(ctx, id, entry.Password, "a much better password", netip.Addr{})
	if err != nil {
		t.Fatal(err)
	}
	id, err = e.s.Authenticate(ctx, tok, ScopeAdmin)
	if err != nil || id.MustChangePassword {
		t.Fatalf("after password change: %+v %v", id, err)
	}
	if code(id.MFAProblem()) != "mfa_required" {
		t.Fatal("the first administrator must still set up a second factor")
	}
	var details string
	e.pool.QueryRow(ctx, `SELECT string_agg(details::text, ' ') FROM audit_logs`).Scan(&details)
	if strings.Contains(details, entry.Password) {
		t.Fatal("the one-time password is in the audit log")
	}
	// Without a configured address nothing happens.
	e2 := newEnv(t, nil)
	if created, err := e2.s.EnsureBootstrapAdmin(ctx); err != nil || created {
		t.Fatal("no bootstrap without BootstrapEmail")
	}
}

// ---------------------------------------------------------------------------
// HTTP level: cookies, CSRF, access levels
// ---------------------------------------------------------------------------

type client struct {
	t      *testing.T
	mux    http.Handler
	origin string
	cookie *http.Cookie
}

func (c *client) do(method, path string, body any) (*httptest.ResponseRecorder, map[string]any) {
	c.t.Helper()
	var rd *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	} else {
		rd = bytes.NewReader(nil)
	}
	r := httptest.NewRequest(method, path, rd)
	r.RemoteAddr = "198.51.100.77:4000"
	if method != http.MethodGet {
		r.Header.Set(httpx.HeaderCSRF, "1")
		r.Header.Set("Origin", c.origin)
	}
	if c.cookie != nil {
		r.AddCookie(c.cookie)
	}
	rec := httptest.NewRecorder()
	c.mux.ServeHTTP(rec, r)
	for _, ck := range rec.Result().Cookies() {
		// The expiry of the cookie of the former path (legacyCookiePath) is not the session.
		if (ck.Name == CookieName || ck.Name == AdminCookieName) && ck.Path == "/" {
			if ck.MaxAge < 0 {
				c.cookie = nil
			} else {
				c.cookie = ck
			}
		}
	}
	var out map[string]any
	if rec.Body.Len() > 0 {
		json.Unmarshal(rec.Body.Bytes(), &out)
	}
	return rec, out
}

func problemCode(body map[string]any) string {
	s, _ := body["code"].(string)
	return s
}

func adminMux(e *env) http.Handler {
	mux := http.NewServeMux()
	rt := httpx.NewRouter(mux, "/api/admin/v1", httpx.RealIP(nil), httpx.CSRF(e.s.AllowedOrigins()...), e.s.Sessions(ScopeAdmin))
	e.s.Handlers(ScopeAdmin).Mount(rt)
	rt.With(Require(PermNodesRead)).Get("/nodes", func(w http.ResponseWriter, r *http.Request) error {
		return httpx.OK(w, []string{}, httpx.NewMeta(time.Now()))
	}, httpx.Doc{Auth: httpx.AuthPermission, Permission: PermNodesRead})
	rt.With(Require(PermNodesWrite)).Post("/nodes/bulk", func(w http.ResponseWriter, r *http.Request) error {
		return httpx.NoContent(w)
	}, httpx.Doc{Auth: httpx.AuthPermission, Permission: PermNodesWrite})
	rt.With(Require(PermUsersWrite)).Post("/users", func(w http.ResponseWriter, r *http.Request) error {
		return httpx.NoContent(w)
	}, httpx.Doc{Auth: httpx.AuthPermission, Permission: PermUsersWrite})
	rt.Fallback()
	return mux
}

// TestSessionCookies checks what the apps rely on when they render a page:
// the session cookie of each scope has the path "/", so the browser sends it
// with page requests, and the two scopes use different names. A cookie of
// the former path that arrives first does not hide a valid one.
func TestSessionCookies(t *testing.T) {
	e := newEnv(t, nil)
	e.user(t, "web@example.org", RoleContributor)
	e.user(t, "ops@example.org", RoleAnalyst)

	web := http.NewServeMux()
	rt := httpx.NewRouter(web, "/api/v1", httpx.RealIP(nil), httpx.CSRF(e.s.AllowedOrigins()...), e.s.Sessions(ScopeWeb))
	e.s.Handlers(ScopeWeb).Mount(rt)
	cases := []struct {
		name, origin, prefix, cookie, legacyPath string
		mux                                      http.Handler
		email                                    string
		session                                  string
	}{
		{"web", "https://netpulse.example", "/api/v1", CookieName, "/api/v1", web, "web@example.org", "/api/v1/me"},
		{"admin", "https://ops.netpulse.example", "/api/admin/v1", AdminCookieName, "/api/admin/v1", adminMux(e), "ops@example.org", "/api/admin/v1/session"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := &client{t: t, mux: tc.mux, origin: tc.origin}
			rec, body := c.do("POST", tc.prefix+"/auth/login", LoginRequest{Email: tc.email, Password: "a good password"})
			if rec.Code != 200 || c.cookie == nil {
				t.Fatalf("login: %d %v", rec.Code, body)
			}
			if c.cookie.Name != tc.cookie || c.cookie.Path != "/" {
				t.Fatalf("session cookie %s on %s, want %s on /", c.cookie.Name, c.cookie.Path, tc.cookie)
			}
			legacyExpired := false
			for _, ck := range rec.Result().Cookies() {
				if ck.Name == CookieName && ck.Path == tc.legacyPath && ck.MaxAge < 0 {
					legacyExpired = true
				}
			}
			if !legacyExpired {
				t.Fatal("login does not expire the cookie of the former path")
			}

			r := httptest.NewRequest("GET", tc.session, nil)
			r.Header.Add("Cookie", tc.cookie+"=stale-token-of-the-former-path")
			r.AddCookie(c.cookie)
			got := httptest.NewRecorder()
			tc.mux.ServeHTTP(got, r)
			if got.Code != 200 {
				t.Fatalf("valid cookie after a stale one: %d %s", got.Code, got.Body.String())
			}

			r = httptest.NewRequest("GET", tc.session, nil)
			r.Header.Add("Cookie", tc.cookie+"=stale-token-of-the-former-path")
			got = httptest.NewRecorder()
			tc.mux.ServeHTTP(got, r)
			cleared := false
			for _, ck := range got.Result().Cookies() {
				if ck.Name == tc.cookie && ck.Path == "/" && ck.MaxAge < 0 {
					cleared = true
				}
			}
			if got.Code != 401 || !cleared {
				t.Fatalf("stale cookie alone: %d, cleared %v", got.Code, cleared)
			}
		})
	}
}

func TestAdminHTTPFlow(t *testing.T) {
	e := newEnv(t, nil)
	e.user(t, "admin@example.org", RoleAdministrator)
	e.user(t, "analyst@example.org", RoleAnalyst)
	mux := adminMux(e)
	c := &client{t: t, mux: mux, origin: "https://ops.netpulse.example"}

	// Anonymous.
	if rec, body := c.do("GET", "/api/admin/v1/nodes", nil); rec.Code != 401 || problemCode(body) != "unauthenticated" {
		t.Fatalf("anonymous: %d %v", rec.Code, body)
	}
	// CSRF: login without the header or from a foreign origin is refused.
	evil := &client{t: t, mux: mux, origin: "https://evil.example"}
	if rec, _ := evil.do("POST", "/api/admin/v1/auth/login", LoginRequest{Email: "admin@example.org", Password: "a good password"}); rec.Code != 403 {
		t.Fatalf("foreign origin: %d", rec.Code)
	}

	rec, body := c.do("POST", "/api/admin/v1/auth/login", LoginRequest{Email: "admin@example.org", Password: "a good password"})
	if rec.Code != 200 || c.cookie == nil {
		t.Fatalf("login: %d %v", rec.Code, body)
	}
	if !c.cookie.HttpOnly || !c.cookie.Secure || c.cookie.SameSite != http.SameSiteLaxMode ||
		c.cookie.Path != "/" || c.cookie.Name != AdminCookieName {
		t.Fatalf("cookie attributes: %+v", c.cookie)
	}
	var info contract.SessionInfo
	b, _ := json.Marshal(body["data"])
	json.Unmarshal(b, &info)
	if info.User.Role != "administrator" || info.MFAVerified || len(info.Permissions) == 0 || !info.MFASetupRequired {
		t.Fatalf("session info: %+v", info)
	}

	// Administrator without MFA: session endpoints work, everything else is refused.
	if rec, _ := c.do("GET", "/api/admin/v1/session", nil); rec.Code != 200 {
		t.Fatalf("session endpoint: %d", rec.Code)
	}
	if rec, body := c.do("GET", "/api/admin/v1/nodes", nil); rec.Code != 401 || problemCode(body) != "mfa_required" {
		t.Fatalf("administrator without MFA: %d %v", rec.Code, body)
	}
	rec, body = c.do("POST", "/api/admin/v1/auth/mfa/setup", nil)
	if rec.Code != 200 {
		t.Fatalf("mfa setup: %d %v", rec.Code, body)
	}
	secret := body["data"].(map[string]any)["secret"].(string)
	before := c.cookie.Value
	otp, _ := totp.GenerateCodeCustom(secret, e.clock.Now(), totpOpts)
	rec, body = c.do("POST", "/api/admin/v1/auth/mfa/enable", CodeRequest{Code: otp})
	if rec.Code != 200 || len(body["data"].(map[string]any)["recovery_codes"].([]any)) != 10 {
		t.Fatalf("mfa enable: %d %v", rec.Code, body)
	}
	if _, still := body["data"].(map[string]any)["session"].(map[string]any)["mfa_setup_required"]; still {
		t.Fatalf("mfa_setup_required after enable: %v", body)
	}
	if c.cookie.Value == before {
		t.Fatal("cookie must rotate after MFA")
	}
	if rec, _ := c.do("GET", "/api/admin/v1/nodes", nil); rec.Code != 200 {
		t.Fatalf("after MFA: %d", rec.Code)
	}
	if rec, _ := c.do("POST", "/api/admin/v1/users", nil); rec.Code != 204 {
		t.Fatalf("administrator may write users: %d", rec.Code)
	}

	// Analyst: reads, cannot mutate.
	a := &client{t: t, mux: mux, origin: "https://ops.netpulse.example"}
	a.do("POST", "/api/admin/v1/auth/login", LoginRequest{Email: "analyst@example.org", Password: "a good password"})
	if rec, _ := a.do("GET", "/api/admin/v1/nodes", nil); rec.Code != 200 {
		t.Fatalf("analyst read: %d", rec.Code)
	}
	if rec, body := a.do("POST", "/api/admin/v1/nodes/bulk", nil); rec.Code != 403 || problemCode(body) != "forbidden" {
		t.Fatalf("analyst write: %d %v", rec.Code, body)
	}

	// Sessions list and logout.
	if rec, body := c.do("GET", "/api/admin/v1/auth/sessions", nil); rec.Code != 200 || len(body["data"].([]any)) != 1 {
		t.Fatalf("sessions: %d %v", rec.Code, body)
	}
	old := c.cookie
	if rec, _ := c.do("POST", "/api/admin/v1/auth/logout", nil); rec.Code != 204 || c.cookie != nil {
		t.Fatalf("logout: %d", rec.Code)
	}
	c.cookie = old
	if rec, _ := c.do("GET", "/api/admin/v1/session", nil); rec.Code != 401 {
		t.Fatalf("session after logout: %d", rec.Code)
	}
	// Unknown route under the prefix: problem+json.
	if rec, body := c.do("GET", "/api/admin/v1/nope", nil); rec.Code != 404 || problemCode(body) != "not_found" {
		t.Fatalf("fallback: %d %v", rec.Code, body)
	}
}

func TestForcedPasswordChangeOverHTTP(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()
	if _, err := e.s.CreateUser(ctx, e.pool, CreateUserInput{Email: "op@example.org", Password: "initial password", Role: RoleOperator,
		EmailVerified: true, MustChangePassword: true}); err != nil {
		t.Fatal(err)
	}
	c := &client{t: t, mux: adminMux(e), origin: "https://ops.netpulse.example"}
	c.do("POST", "/api/admin/v1/auth/login", LoginRequest{Email: "op@example.org", Password: "initial password"})
	if rec, body := c.do("GET", "/api/admin/v1/nodes", nil); rec.Code != 403 || problemCode(body) != "password_change_required" {
		t.Fatalf("before password change: %d %v", rec.Code, body)
	}
	rec, body := c.do("POST", "/api/admin/v1/auth/password/change", PasswordChangeRequest{CurrentPassword: "initial password", NewPassword: "a better password"})
	if rec.Code != 200 {
		t.Fatalf("password change: %d %v", rec.Code, body)
	}
	if rec, _ := c.do("GET", "/api/admin/v1/nodes", nil); rec.Code != 200 {
		t.Fatalf("after password change: %d", rec.Code)
	}
}

func TestAPIKeyMiddlewareAndRateKey(t *testing.T) {
	e := newEnv(t, nil)
	uid := e.user(t, "keys@example.org", RoleContributor)
	created, err := e.s.CreateAPIKey(context.Background(), e.pool, CreateAPIKeyInput{UserID: &uid, Name: "k", RateLimitPerMin: 2})
	if err != nil {
		t.Fatal(err)
	}
	h := httpx.Chain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }),
		httpx.RealIP(nil), e.s.APIKeys(), httpx.RateLimit(e.s.Limiter(), "public", time.Minute, PublicRateKey(1)))
	get := func(auth, remote string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/api/v1/overview", nil)
		r.RemoteAddr = remote
		if auth != "" {
			r.Header.Set("Authorization", auth)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}
	if rec := get("Bearer np_aaaaaaaa_"+strings.Repeat("b", 52), "192.0.2.1:1"); rec.Code != 401 {
		t.Fatalf("invalid key: %d", rec.Code)
	}
	// The key has its own budget (2), independent of the address budget (1).
	if a, b, c := get("Bearer "+created.Key, "192.0.2.2:1"), get("Bearer "+created.Key, "192.0.2.3:1"), get("Bearer "+created.Key, "192.0.2.4:1"); a.Code != 204 || b.Code != 204 || c.Code != 429 {
		t.Fatalf("per-key limit: %d %d %d", a.Code, b.Code, c.Code)
	} else if a.Header().Get("RateLimit-Limit") != "2" {
		t.Fatalf("RateLimit-Limit: %q", a.Header().Get("RateLimit-Limit"))
	}
	if a, b := get("", "192.0.2.9:1"), get("", "192.0.2.9:1"); a.Code != 204 || b.Code != 429 {
		t.Fatalf("anonymous limit: %d %d", a.Code, b.Code)
	}
}
