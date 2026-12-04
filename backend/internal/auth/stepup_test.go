package auth

import (
	"context"
	"errors"
	"net/netip"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/pquerna/otp/totp"
)

var stepUpCode = regexp.MustCompile(`code is: ([a-z2-7]{5}-[a-z2-7]{5})`)

// A passkey-only account proves itself with a passkey or a mailed code.
func TestStepUpPasskeyOnlyAccount(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()
	uid := e.user(t, "pia@example.org", RoleContributor)
	id := e.session(t, "pia@example.org", ScopeWeb)
	k := newSoftKey(t, "https://netpulse.example")
	e.register(t, id, k, "laptop")
	if _, err := e.pool.Exec(ctx, `UPDATE users SET password_hash = NULL WHERE id = $1`, uid); err != nil {
		t.Fatal(err)
	}
	if has, err := e.s.HasPassword(ctx, e.pool, uid); err != nil || has {
		t.Fatalf("has password: %v %v", has, err)
	}

	if err := e.s.CheckStepUp(ctx, id, StepUp{}, "test", testIP); !errors.Is(err, ErrNoStepUp) {
		t.Fatalf("no proof: %v", err)
	}
	if err := e.s.CheckStepUp(ctx, id, StepUp{Password: "a good password"}, "test", testIP); code(err) != "validation" ||
		!strings.Contains(err.Error(), "no password") {
		t.Fatalf("password of an account without one: %v", err)
	}

	// Passkey: an answer to a fresh challenge works once.
	opts, err := e.s.BeginPasskeyMFA(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	assertion := &PasskeyAssertion{ChallengeID: opts.ChallengeID, Credential: k.get(opts)}
	if err := e.s.CheckStepUp(ctx, id, StepUp{Passkey: assertion}, "test", testIP); err != nil {
		t.Fatalf("passkey: %v", err)
	}
	if err := e.s.CheckStepUp(ctx, id, StepUp{Passkey: assertion}, "test", testIP); err == nil {
		t.Fatal("a passkey answer worked twice")
	}

	// Mail code: single use, any case, with or without the dash; a new code
	// replaces the open one.
	if err := e.s.SendStepUpCode(ctx, id, "delete your account", testIP); err != nil {
		t.Fatal(err)
	}
	first := stepUpCode.FindStringSubmatch(e.mail.last(t, e.s).Text)
	if first == nil {
		t.Fatal("no code in the mail")
	}
	if err := e.s.SendStepUpCode(ctx, id, "delete your account", testIP); err != nil {
		t.Fatal(err)
	}
	m := e.mail.last(t, e.s)
	second := stepUpCode.FindStringSubmatch(m.Text)
	if m.To != "pia@example.org" || !strings.Contains(m.Text, "delete your account") || second == nil {
		t.Fatalf("code mail: %+v", m)
	}
	if err := e.s.CheckStepUp(ctx, id, StepUp{MailCode: first[1]}, "test", testIP); code(err) != "validation" {
		t.Fatalf("replaced code: %v", err)
	}
	typed := strings.ToUpper(strings.ReplaceAll(second[1], "-", " "))
	if err := e.s.CheckStepUp(ctx, id, StepUp{MailCode: typed}, "test", testIP); err != nil {
		t.Fatalf("mail code: %v", err)
	}
	if err := e.s.CheckStepUp(ctx, id, StepUp{MailCode: second[1]}, "test", testIP); code(err) != "validation" {
		t.Fatalf("a code worked twice: %v", err)
	}
	if err := e.s.SendStepUpCode(ctx, id, "x", testIP); err != nil {
		t.Fatal(err)
	}
	if err := e.s.SendStepUpCode(ctx, id, "x", testIP); code(err) != "rate_limited" {
		t.Fatalf("fourth code mail: %v", err)
	}
	if n := e.auditCount(t, "auth.step_up_failed"); n != 4 {
		t.Errorf("failed step-ups audited: %d", n)
	}
}

// The sign-in hook runs when a sign-in completes, not before the second
// factor.
func TestSignInHook(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()
	var mu sync.Mutex
	calls := map[uuid.UUID]int{}
	cancel := true
	s := newServiceWithHook(t, e, func(_ context.Context, tx pgx.Tx, userID uuid.UUID, _ netip.Addr) (bool, error) {
		var one int
		if err := tx.QueryRow(ctx, `SELECT 1 FROM users WHERE id = $1`, userID).Scan(&one); err != nil {
			return false, err
		}
		mu.Lock()
		defer mu.Unlock()
		calls[userID]++
		return cancel, nil
	})
	got := func(id uuid.UUID) int { mu.Lock(); defer mu.Unlock(); return calls[id] }
	login := func(email string) *LoginResult {
		t.Helper()
		res, err := s.Login(ctx, LoginInput{Email: email, Password: "a good password", Scope: ScopeWeb,
			IP: netip.MustParseAddr("198.51.100.20"), UserAgent: "test", RateKey: uuid.NewString()})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}

	// Password without a second factor.
	plain := e.user(t, "paul@example.org", RoleContributor)
	login("paul@example.org")
	if got(plain) != 1 {
		t.Fatalf("password sign-in: %d calls", got(plain))
	}
	m := e.mail.last(t, s)
	if m.To != "paul@example.org" || !strings.Contains(m.Subject, "account deletion cancelled") {
		t.Fatalf("mail: %+v", m)
	}
	if _, err := s.Login(ctx, LoginInput{Email: "paul@example.org", Password: "wrong", Scope: ScopeWeb,
		IP: netip.MustParseAddr("198.51.100.20"), RateKey: uuid.NewString()}); err == nil || got(plain) != 1 {
		t.Fatalf("a failed sign-in ran the hook: %v %d", err, got(plain))
	}

	// TOTP: the hook waits for the code.
	cancel = false
	totpUser := e.user(t, "tina@example.org", RoleContributor)
	res := login("tina@example.org")
	setup, err := s.SetupTOTP(ctx, res.Identity, netip.Addr{})
	if err != nil {
		t.Fatal(err)
	}
	gen := func() string { c, _ := totp.GenerateCodeCustom(setup.Secret, e.clock.Now(), totpOpts); return c }
	if _, _, err := s.EnableTOTP(ctx, res.Identity, gen(), netip.Addr{}); err != nil {
		t.Fatal(err)
	}
	e.clock.Add(time.Minute)
	before := got(totpUser)
	res = login("tina@example.org")
	if got(totpUser) != before {
		t.Fatal("the hook ran before the second factor")
	}
	if _, err := s.VerifyMFA(ctx, res.Identity, gen(), netip.Addr{}); err != nil {
		t.Fatal(err)
	}
	if got(totpUser) != before+1 {
		t.Fatalf("TOTP: %d calls", got(totpUser)-before)
	}

	// Passkey sign-in and passkey as the second factor.
	pkUser := e.user(t, "pia@example.org", RoleContributor)
	k := newSoftKey(t, "https://netpulse.example")
	id := login("pia@example.org").Identity
	opts, err := s.BeginPasskeyRegistration(ctx, id, "a good password", testIP)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.FinishPasskeyRegistration(ctx, id, PasskeyRegisterFinish{ChallengeID: opts.ChallengeID, Name: "key", Credential: k.create(opts)}, testIP); err != nil {
		t.Fatal(err)
	}
	before = got(pkUser)
	lopts, err := s.BeginPasskeyLogin(ctx, ScopeWeb, uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.FinishPasskeyLogin(ctx, PasskeyLoginInput{Assertion: PasskeyAssertion{ChallengeID: lopts.ChallengeID, Credential: k.get(lopts)},
		Scope: ScopeWeb, IP: testIP, UserAgent: "test", RateKey: uuid.NewString()}); err != nil {
		t.Fatal(err)
	}
	if got(pkUser) != before+1 {
		t.Fatalf("passkey sign-in: %d calls", got(pkUser)-before)
	}
	pw := login("pia@example.org").Identity
	if got(pkUser) != before+1 {
		t.Fatal("the hook ran before the passkey as second factor")
	}
	mopts, err := s.BeginPasskeyMFA(ctx, pw)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.VerifyPasskeyMFA(ctx, pw, PasskeyAssertion{ChallengeID: mopts.ChallengeID, Credential: k.get(mopts)}, testIP); err != nil {
		t.Fatal(err)
	}
	if got(pkUser) != before+2 {
		t.Fatalf("passkey second factor: %d calls", got(pkUser)-before)
	}

	// A failing hook fails the sign-in.
	failing := newServiceWithHook(t, e, func(context.Context, pgx.Tx, uuid.UUID, netip.Addr) (bool, error) {
		return false, errors.New("boom")
	})
	if _, err := failing.Login(ctx, LoginInput{Email: "paul@example.org", Password: "a good password", Scope: ScopeWeb,
		IP: netip.MustParseAddr("198.51.100.20"), RateKey: uuid.NewString()}); err == nil {
		t.Fatal("a failing hook let the sign-in through")
	}
}

func newServiceWithHook(t *testing.T, e *env, hook SignInHook) *Service {
	t.Helper()
	s, err := New(Deps{Pool: e.pool, Clock: e.clock.Now, Mailer: e.mail, Options: e.s.Options(), OnSignIn: hook})
	if err != nil {
		t.Fatal(err)
	}
	return s
}
