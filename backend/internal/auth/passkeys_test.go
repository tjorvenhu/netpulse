package auth

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/go-webauthn/webauthn/protocol/webauthncbor"
	"github.com/google/uuid"
)

// softKey is a software authenticator: one ES256 credential that answers
// creation and request options the way a browser and an authenticator do
// (attestation "none").
type softKey struct {
	t       *testing.T
	origin  string
	credID  []byte
	key     *ecdsa.PrivateKey
	handle  []byte
	counter uint32
	uv      bool
	synced  bool
}

func newSoftKey(t *testing.T, origin string) *softKey {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id := make([]byte, 32)
	_, _ = rand.Read(id)
	return &softKey{t: t, origin: origin, credID: id, key: key, uv: true}
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func unb64(t *testing.T, s string) []byte {
	t.Helper()
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(s, "="))
	if err != nil {
		t.Fatalf("base64url %q: %v", s, err)
	}
	return b
}

type optionsJSON struct {
	Challenge string `json:"challenge"`
	RPID      string `json:"rpId"`
	RP        struct {
		ID string `json:"id"`
	} `json:"rp"`
	User struct {
		ID string `json:"id"`
	} `json:"user"`
	UserVerification string `json:"userVerification"`
	AllowCredentials []struct {
		ID string `json:"id"`
	} `json:"allowCredentials"`
	ExcludeCredentials []struct {
		ID string `json:"id"`
	} `json:"excludeCredentials"`
}

func parseOptions(t *testing.T, o *PasskeyOptions) optionsJSON {
	t.Helper()
	var out optionsJSON
	if err := json.Unmarshal(o.PublicKey, &out); err != nil {
		t.Fatalf("options: %v (%s)", err, o.PublicKey)
	}
	return out
}

func (k *softKey) clientData(typ, challenge string) []byte {
	b, _ := json.Marshal(map[string]any{"type": typ, "challenge": challenge, "origin": k.origin, "crossOrigin": false})
	return b
}

func (k *softKey) flags(attested bool) byte {
	f := byte(0x01) // UP
	if k.uv {
		f |= 0x04
	}
	if k.synced {
		f |= 0x08 | 0x10 // BE, BS
	}
	if attested {
		f |= 0x40
	}
	return f
}

func (k *softKey) authData(rpID string, attested bool) []byte {
	h := sha256.Sum256([]byte(rpID))
	out := append([]byte{}, h[:]...)
	out = append(out, k.flags(attested))
	out = binary.BigEndian.AppendUint32(out, k.counter)
	if attested {
		out = append(out, make([]byte, 16)...) // AAGUID
		out = binary.BigEndian.AppendUint16(out, uint16(len(k.credID)))
		out = append(out, k.credID...)
		x, y := make([]byte, 32), make([]byte, 32)
		k.key.PublicKey.X.FillBytes(x)
		k.key.PublicKey.Y.FillBytes(y)
		cose, err := webauthncbor.Marshal(map[int]any{1: 2, 3: -7, -1: 1, -2: x, -3: y})
		if err != nil {
			k.t.Fatal(err)
		}
		out = append(out, cose...)
	}
	return out
}

// create answers creation options.
func (k *softKey) create(o *PasskeyOptions) json.RawMessage {
	opts := parseOptions(k.t, o)
	k.handle = unb64(k.t, opts.User.ID)
	cd := k.clientData("webauthn.create", opts.Challenge)
	att, err := webauthncbor.Marshal(map[string]any{"fmt": "none", "attStmt": map[string]any{}, "authData": k.authData(opts.RP.ID, true)})
	if err != nil {
		k.t.Fatal(err)
	}
	b, _ := json.Marshal(map[string]any{
		"id": b64(k.credID), "rawId": b64(k.credID), "type": "public-key", "authenticatorAttachment": "platform",
		"clientExtensionResults": map[string]any{},
		"response":               map[string]any{"clientDataJSON": b64(cd), "attestationObject": b64(att), "transports": []string{"internal", "hybrid"}},
	})
	return b
}

// get answers request options with the next counter value.
func (k *softKey) get(o *PasskeyOptions) json.RawMessage {
	opts := parseOptions(k.t, o)
	k.counter++
	return k.getWith(opts.Challenge, opts.RPID, k.counter)
}

func (k *softKey) getWith(challenge, rpID string, counter uint32) json.RawMessage {
	cd := k.clientData("webauthn.get", challenge)
	h := sha256.Sum256([]byte(rpID))
	ad := append(append([]byte{}, h[:]...), k.flags(false))
	ad = binary.BigEndian.AppendUint32(ad, counter)
	cdh := sha256.Sum256(cd)
	digest := sha256.Sum256(append(append([]byte{}, ad...), cdh[:]...))
	sig, err := ecdsa.SignASN1(rand.Reader, k.key, digest[:])
	if err != nil {
		k.t.Fatal(err)
	}
	b, _ := json.Marshal(map[string]any{
		"id": b64(k.credID), "rawId": b64(k.credID), "type": "public-key", "clientExtensionResults": map[string]any{},
		"response": map[string]any{"clientDataJSON": b64(cd), "authenticatorData": b64(ad), "signature": b64(sig), "userHandle": b64(k.handle)},
	})
	return b
}

var testIP = netip.MustParseAddr("198.51.100.30")

func (e *env) session(t *testing.T, email, scope string) *Identity {
	t.Helper()
	res, err := e.login(t, email, "a good password", scope)
	if err != nil {
		t.Fatal(err)
	}
	return res.Identity
}

// register creates a passkey for the identity's site and returns it.
func (e *env) register(t *testing.T, id *Identity, k *softKey, name string) *PasskeyRegistered {
	t.Helper()
	ctx := context.Background()
	opts, err := e.s.BeginPasskeyRegistration(ctx, id, "a good password", testIP)
	if err != nil {
		t.Fatal(err)
	}
	out, _, err := e.s.FinishPasskeyRegistration(ctx, id, PasskeyRegisterFinish{ChallengeID: opts.ChallengeID, Name: name, Credential: k.create(opts)}, testIP)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func (e *env) passkeyLogin(t *testing.T, k *softKey, scope string) (*LoginResult, error) {
	t.Helper()
	ctx := context.Background()
	opts, err := e.s.BeginPasskeyLogin(ctx, scope, uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	return e.s.FinishPasskeyLogin(ctx, PasskeyLoginInput{Assertion: PasskeyAssertion{ChallengeID: opts.ChallengeID, Credential: k.get(opts)},
		Scope: scope, IP: testIP, UserAgent: "test", RateKey: uuid.NewString()})
}

func TestRelyingParties(t *testing.T) {
	cases := []struct {
		name, public, admin string
		web, adm            string
	}{
		{"admin below the public host", "https://netpulse.example", "https://ops.netpulse.example", "netpulse.example", "netpulse.example"},
		{"same host", "https://netpulse.example", "https://netpulse.example:8443", "netpulse.example", "netpulse.example"},
		{"separate domains", "https://netpulse.example", "https://ops.other.example", "netpulse.example", "ops.other.example"},
		{"localhost over http", "http://localhost:3000", "http://localhost:3001", "localhost", "localhost"},
		// Chromium: "The relying party ID is not a registrable domain suffix of, nor equal to the current domain."
		{"admin below localhost", "http://localhost:3000", "http://admin.localhost:3001", "localhost", "admin.localhost"},
		{"plain http elsewhere", "http://netpulse.example", "https://ops.netpulse.example", "", "ops.netpulse.example"},
		{"ip address", "https://192.0.2.10", "https://[2001:db8::1]", "", ""},
		{"not configured", "", "", "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rps := newRelyingParties(Options{PublicURL: c.public, AdminURL: c.admin, BrandName: "NetPulse"})
			got := func(scope string) string {
				if rp := rps[scope]; rp != nil {
					return rp.id
				}
				return ""
			}
			if got(ScopeWeb) != c.web || got(ScopeAdmin) != c.adm {
				t.Fatalf("web %q admin %q, want %q %q", got(ScopeWeb), got(ScopeAdmin), c.web, c.adm)
			}
		})
	}
}

func TestPasskeyRegistrationAndLogin(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()
	uid := e.user(t, "pia@example.org", RoleContributor)
	id := e.session(t, "pia@example.org", ScopeWeb)
	other := e.session(t, "pia@example.org", ScopeWeb)

	// The password is checked before a challenge is handed out.
	if _, err := e.s.BeginPasskeyRegistration(ctx, id, "wrong password", testIP); code(err) != "validation" {
		t.Fatalf("wrong password: %v", err)
	}
	k := newSoftKey(t, "https://netpulse.example")
	opts, err := e.s.BeginPasskeyRegistration(ctx, id, "a good password", testIP)
	if err != nil {
		t.Fatal(err)
	}
	if o := parseOptions(t, opts); o.RP.ID != "netpulse.example" || string(unb64(t, o.User.ID)) != string(uid[:]) {
		t.Fatalf("options: %+v", o)
	}
	cred := k.create(opts)
	reg, token, err := e.s.FinishPasskeyRegistration(ctx, id, PasskeyRegisterFinish{ChallengeID: opts.ChallengeID, Name: " Laptop ", Credential: cred}, testIP)
	if err != nil {
		t.Fatal(err)
	}
	// The first factor of the account: recovery codes, verified session with a
	// new token, other sessions ended.
	if len(reg.RecoveryCodes) != recoveryCodeCount || token == "" || !reg.Session.MFAVerified || !reg.Session.User.MFAEnabled {
		t.Fatalf("first passkey: codes %d token %q session %+v", len(reg.RecoveryCodes), token, reg.Session)
	}
	if reg.Passkey.Name != "Laptop" || reg.Passkey.Site != "netpulse.example" || !reg.Passkey.UsableHere {
		t.Fatalf("passkey: %+v", reg.Passkey)
	}
	var revoked bool
	if err := e.pool.QueryRow(ctx, `SELECT revoked_at IS NOT NULL FROM sessions WHERE id = $1`, other.SessionID).Scan(&revoked); err != nil || !revoked {
		t.Fatalf("other session not ended: %v %v", revoked, err)
	}
	// The challenge is single-use.
	if _, _, err := e.s.FinishPasskeyRegistration(ctx, id, PasskeyRegisterFinish{ChallengeID: opts.ChallengeID, Credential: cred}, testIP); code(err) != "validation" {
		t.Fatalf("reused challenge: %v", err)
	}
	// The same authenticator cannot be registered twice: it is excluded and
	// a second answer with the same credential is a conflict.
	opts2, err := e.s.BeginPasskeyRegistration(ctx, id, "a good password", testIP)
	if err != nil {
		t.Fatal(err)
	}
	if o := parseOptions(t, opts2); len(o.ExcludeCredentials) != 1 || o.ExcludeCredentials[0].ID != b64(k.credID) {
		t.Fatalf("exclusions: %+v", o.ExcludeCredentials)
	}
	if _, _, err := e.s.FinishPasskeyRegistration(ctx, id, PasskeyRegisterFinish{ChallengeID: opts2.ChallengeID, Credential: k.create(opts2)}, testIP); code(err) != "conflict" {
		t.Fatalf("duplicate: %v", err)
	}

	// Sign-in with the passkey: both factors, in both scopes of the same
	// relying party (contributors cannot open the admin scope).
	res, err := e.passkeyLogin(t, k, ScopeWeb)
	if err != nil {
		t.Fatal(err)
	}
	if res.Identity.UserID != uid || !res.Identity.MFAVerified || !res.Identity.MFAEnabled {
		t.Fatalf("identity: %+v", res.Identity)
	}
	got, err := e.s.Authenticate(ctx, res.Token, ScopeWeb)
	if err != nil || !got.MFAVerified {
		t.Fatalf("session after passkey login: %+v %v", got, err)
	}
	k.origin = "https://ops.netpulse.example"
	if _, err := e.passkeyLogin(t, k, ScopeAdmin); code(err) != "forbidden" {
		t.Fatalf("contributor in admin scope: %v", err)
	}
	k.origin = "https://netpulse.example"
	if n := e.auditCount(t, "auth.passkey_registered"); n != 1 {
		t.Fatalf("audit registered: %d", n)
	}
	var method string
	if err := e.pool.QueryRow(ctx, `SELECT details->>'method' FROM audit_logs WHERE action = 'auth.login' ORDER BY at DESC, id DESC LIMIT 1`).Scan(&method); err != nil || method != "passkey" {
		t.Fatalf("login audit method %q %v", method, err)
	}

	// A password sign-in now needs the second factor; the passkey gives it.
	pw := e.session(t, "pia@example.org", ScopeWeb)
	if !pw.MFAEnabled || pw.MFAVerified {
		t.Fatalf("password session: %+v", pw)
	}
	mopts, err := e.s.BeginPasskeyMFA(ctx, pw)
	if err != nil {
		t.Fatal(err)
	}
	if o := parseOptions(t, mopts); len(o.AllowCredentials) != 1 {
		t.Fatalf("allow list: %+v", o)
	}
	if _, err := e.s.VerifyPasskeyMFA(ctx, pw, PasskeyAssertion{ChallengeID: mopts.ChallengeID, Credential: k.get(mopts)}, testIP); err != nil {
		t.Fatal(err)
	}
	if !pw.MFAVerified {
		t.Fatal("session not verified")
	}
	// Recovery codes work at the second-factor step without TOTP.
	pw2 := e.session(t, "pia@example.org", ScopeWeb)
	if _, err := e.s.VerifyMFA(ctx, pw2, reg.RecoveryCodes[0], testIP); err != nil {
		t.Fatalf("recovery code: %v", err)
	}
	// New recovery codes with a passkey as proof.
	ropts, err := e.s.BeginPasskeyMFA(ctx, pw)
	if err != nil {
		t.Fatal(err)
	}
	codes, err := e.s.RegenerateRecoveryCodes(ctx, pw, "", &PasskeyAssertion{ChallengeID: ropts.ChallengeID, Credential: k.get(ropts)}, testIP)
	if err != nil || len(codes) != recoveryCodeCount {
		t.Fatalf("renew codes: %d %v", len(codes), err)
	}

	list, err := e.s.ListPasskeys(ctx, pw)
	if err != nil || len(list) != 1 || list[0].LastUsedAt == nil {
		t.Fatalf("list: %+v %v", list, err)
	}
	renamed, err := e.s.RenamePasskey(ctx, pw, uuid.MustParse(list[0].ID), "Phone", testIP)
	if err != nil || renamed.Name != "Phone" {
		t.Fatalf("rename: %+v %v", renamed, err)
	}
	if _, err := e.s.RenamePasskey(ctx, pw, uuid.MustParse(list[0].ID), strings.Repeat("x", 65), testIP); code(err) != "validation" {
		t.Fatalf("long name: %v", err)
	}
	st, err := e.s.MFAStatus(ctx, pw)
	if err != nil || st.TOTP || st.Passkeys != 1 || st.PasskeysHere != 1 || st.RecoveryCodes != recoveryCodeCount || st.PasskeySite != "netpulse.example" {
		t.Fatalf("status: %+v %v", st, err)
	}
}

func TestPasskeyAssertionsAreChecked(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()
	e.user(t, "otto@example.org", RoleContributor)
	id := e.session(t, "otto@example.org", ScopeWeb)
	k := newSoftKey(t, "https://netpulse.example")
	e.register(t, id, k, "Key")

	begin := func() *PasskeyOptions {
		o, err := e.s.BeginPasskeyLogin(ctx, ScopeWeb, uuid.NewString())
		if err != nil {
			t.Fatal(err)
		}
		return o
	}
	finish := func(o *PasskeyOptions, cred json.RawMessage) error {
		_, err := e.s.FinishPasskeyLogin(ctx, PasskeyLoginInput{Assertion: PasskeyAssertion{ChallengeID: o.ChallengeID, Credential: cred},
			Scope: ScopeWeb, IP: testIP, RateKey: uuid.NewString()})
		return err
	}

	// Wrong origin.
	o := begin()
	evil := *k
	evil.origin = "https://evil.example"
	evil.counter = k.counter
	if err := finish(o, evil.get(o)); code(err) != "unauthenticated" {
		t.Fatalf("foreign origin: %v", err)
	}
	// The challenge is gone after a failed answer.
	if err := finish(o, k.get(o)); code(err) != "validation" {
		t.Fatalf("challenge after failure: %v", err)
	}
	// Sign-in needs user verification.
	o = begin()
	k.uv = false
	if err := finish(o, k.get(o)); code(err) != "unauthenticated" {
		t.Fatalf("without user verification: %v", err)
	}
	k.uv = true
	// An expired challenge.
	o = begin()
	e.clock.Add(passkeyChallengeTTL + time.Second)
	if err := finish(o, k.get(o)); code(err) != "validation" {
		t.Fatalf("expired: %v", err)
	}
	// A challenge of another purpose or scope does not work.
	mo, err := e.s.BeginPasskeyMFA(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if err := finish(mo, k.get(mo)); code(err) != "validation" {
		t.Fatalf("mfa challenge for login: %v", err)
	}
	// A key that is not registered.
	o = begin()
	stranger := newSoftKey(t, "https://netpulse.example")
	stranger.handle = k.handle
	if err := finish(o, stranger.get(o)); code(err) != "unauthenticated" {
		t.Fatalf("unknown key: %v", err)
	}

	// The counter must grow: an older value marks the passkey as cloned and
	// it is refused from then on, even with a fresh counter.
	o = begin()
	if err := finish(o, k.get(o)); err != nil {
		t.Fatal(err)
	}
	o = begin()
	opts := parseOptions(t, o)
	if err := finish(o, k.getWith(opts.Challenge, opts.RPID, k.counter)); code(err) != "unauthenticated" {
		t.Fatalf("repeated counter: %v", err)
	}
	if n := e.auditCount(t, "auth.passkey_clone_warning"); n != 1 {
		t.Fatalf("clone audit: %d", n)
	}
	o = begin()
	if err := finish(o, k.get(o)); code(err) != "forbidden" {
		t.Fatalf("after clone warning: %v", err)
	}
	list, err := e.s.ListPasskeys(ctx, id)
	if err != nil || len(list) != 1 || list[0].CloneWarningAt == nil {
		t.Fatalf("list: %+v %v", list, err)
	}
	// A blocked passkey is not offered as second factor.
	pw := e.session(t, "otto@example.org", ScopeWeb)
	if _, err := e.s.BeginPasskeyMFA(ctx, pw); code(err) != "conflict" {
		t.Fatalf("mfa with blocked passkey: %v", err)
	}
}

func TestPasskeyDeleteAndFactorRules(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()

	// A contributor removes the last factor: codes go, other sessions end.
	e.user(t, "cara@example.org", RoleContributor)
	id := e.session(t, "cara@example.org", ScopeWeb)
	k := newSoftKey(t, "https://netpulse.example")
	reg := e.register(t, id, k, "Key")
	other, err := e.passkeyLogin(t, k, ScopeWeb)
	if err != nil {
		t.Fatal(err)
	}
	pid := uuid.MustParse(reg.Passkey.ID)
	if _, err := e.s.DeletePasskey(ctx, id, pid, "wrong password", testIP); code(err) != "validation" {
		t.Fatalf("wrong password: %v", err)
	}
	token, err := e.s.DeletePasskey(ctx, id, pid, "a good password", testIP)
	if err != nil || token == "" || id.MFAEnabled {
		t.Fatalf("delete last: %q %v %+v", token, err, id)
	}
	if _, err := e.s.Authenticate(ctx, other.Token, ScopeWeb); code(err) != "unauthenticated" {
		t.Fatalf("other session after last factor removed: %v", err)
	}
	var codes int
	if err := e.pool.QueryRow(ctx, `SELECT cardinality(recovery_codes_hash) FROM users WHERE email = 'cara@example.org'`).Scan(&codes); err != nil || codes != 0 {
		t.Fatalf("recovery codes left: %d %v", codes, err)
	}
	if _, err := e.s.DeletePasskey(ctx, id, pid, "a good password", testIP); code(err) != "not_found" {
		t.Fatalf("delete twice: %v", err)
	}

	// An administrator: a passkey satisfies the required second factor, and
	// the last one cannot be removed.
	adminID := e.user(t, "ada@example.org", RoleAdministrator)
	adm := e.session(t, "ada@example.org", ScopeAdmin)
	if err := adm.MFAProblem(); code(err) != "mfa_required" {
		t.Fatalf("admin without factor: %v", err)
	}
	ak := newSoftKey(t, "https://ops.netpulse.example")
	areg := e.register(t, adm, ak, "Admin key")
	if err := adm.MFAProblem(); err != nil {
		t.Fatalf("admin after passkey: %v", err)
	}
	if areg.Passkey.Site != "netpulse.example" {
		t.Fatalf("admin passkey site: %s", areg.Passkey.Site)
	}
	res, err := e.passkeyLogin(t, ak, ScopeAdmin)
	if err != nil || res.Identity.MFAProblem() != nil {
		t.Fatalf("admin passkey login: %v %+v", err, res)
	}
	if _, err := e.s.DeletePasskey(ctx, adm, uuid.MustParse(areg.Passkey.ID), "a good password", testIP); code(err) != "conflict" {
		t.Fatalf("admin deletes last factor: %v", err)
	}
	// With TOTP disabled the passkey stays the factor.
	if _, err := e.s.DisableTOTP(ctx, adm, "a good password", "123456", testIP); code(err) != "conflict" {
		t.Fatalf("disable totp that is not enabled: %v", err)
	}

	// Reset by an administrator removes passkeys too.
	if err := e.s.ResetMFA(ctx, e.pool, adminID); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM webauthn_credentials WHERE user_id = $1`, adminID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("passkeys after reset: %d %v", n, err)
	}
}

func TestPasskeysOnSeparateDomains(t *testing.T) {
	e := newEnv(t, func(o *Options) { o.AdminURL = "https://ops.other.example" })
	ctx := context.Background()
	e.user(t, "sam@example.org", RoleOperator)
	web := e.session(t, "sam@example.org", ScopeWeb)
	k := newSoftKey(t, "https://netpulse.example")
	e.register(t, web, k, "Web key")
	// The web passkey is listed in the admin scope but does not work there.
	adm := e.session(t, "sam@example.org", ScopeAdmin)
	if _, err := e.s.VerifyMFA(ctx, adm, "not a code", testIP); code(err) != "validation" {
		t.Fatalf("code: %v", err)
	}
	if _, err := e.s.BeginPasskeyMFA(ctx, adm); code(err) != "conflict" {
		t.Fatalf("web passkey in admin scope: %v", err)
	}
	st, err := e.s.MFAStatus(ctx, adm)
	if err != nil || st.Passkeys != 1 || st.PasskeysHere != 0 || st.PasskeySite != "ops.other.example" {
		t.Fatalf("status: %+v %v", st, err)
	}
	if _, err := e.passkeyLogin(t, k, ScopeAdmin); code(err) != "unauthenticated" {
		t.Fatalf("web passkey login in admin scope: %v", err)
	}
}

func TestPasskeysUnavailableWithoutSite(t *testing.T) {
	e := newEnv(t, func(o *Options) { o.PublicURL = "http://192.0.2.1" })
	if _, err := e.s.BeginPasskeyLogin(context.Background(), ScopeWeb, "x"); code(err) != "unavailable" {
		t.Fatalf("no relying party: %v", err)
	}
}
