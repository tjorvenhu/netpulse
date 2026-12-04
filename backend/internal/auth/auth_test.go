package auth

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pquerna/otp/totp"

	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
)

func TestPasswordHashing(t *testing.T) {
	hash, err := HashPassword("correct horse battery", DefaultArgon2)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(hash, "$argon2id$v=19$m=19456,t=2,p=1$") {
		t.Fatalf("hash does not carry the OWASP parameters: %s", hash)
	}
	ok, params, err := VerifyPassword("correct horse battery", hash)
	if err != nil || !ok || params.MemoryKiB != 19456 || params.Time != 2 {
		t.Fatalf("verify: %v %v %+v", ok, err, params)
	}
	if ok, _, _ := VerifyPassword("correct horse batterx", hash); ok {
		t.Fatal("wrong password accepted")
	}
	other, _ := HashPassword("correct horse battery", DefaultArgon2)
	if other == hash {
		t.Fatal("two hashes of the same password must differ (salt)")
	}
	// A hash with weaker parameters still verifies and is flagged for upgrade.
	weak, _ := HashPassword("correct horse battery", Argon2Params{MemoryKiB: 64, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32})
	ok, params, err = VerifyPassword("correct horse battery", weak)
	if err != nil || !ok || !params.weakerThan(DefaultArgon2) {
		t.Fatalf("weak hash: %v %v %+v", ok, err, params)
	}
	for _, bad := range []string{"", "plain", "$argon2i$v=19$m=64,t=1,p=1$c2FsdHNhbHQ$aGFzaGhhc2hoYXNoaGFzaA",
		"$argon2id$v=19$m=99999999,t=1,p=1$c2FsdHNhbHQ$aGFzaGhhc2hoYXNoaGFzaA", "$argon2id$v=19$m=64,t=1,p=1$!$!"} {
		if ok, _, err := VerifyPassword("x", bad); ok || err == nil {
			t.Fatalf("malformed hash %q must be rejected", bad)
		}
	}
}

func TestPasswordPolicy(t *testing.T) {
	cases := []struct {
		pw, email string
		ok        bool
	}{
		{"short", "", false},
		{"nine char", "", false},
		{"ten chars!", "", true},
		{strings.Repeat("a", 128), "", true},
		{strings.Repeat("a", 129), "", false},
		{"someone@example.org", "Someone@Example.org", false},
		{"pässwörter-zählen", "", true},
	}
	for _, tc := range cases {
		if err := ValidatePassword(tc.pw, tc.email); (err == nil) != tc.ok {
			t.Errorf("ValidatePassword(%q): %v, want ok=%v", tc.pw, err, tc.ok)
		}
	}
}

func TestBox(t *testing.T) {
	key := []byte(strings.Repeat("k", 32))
	box, err := NewBox(key, "totp")
	if err != nil {
		t.Fatal(err)
	}
	ct, err := box.Seal([]byte("JBSWY3DPEHPK3PXP"), []byte("user-1"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(ct), "JBSWY3DP") {
		t.Fatal("ciphertext contains the plaintext")
	}
	if pt, err := box.Open(ct, []byte("user-1")); err != nil || string(pt) != "JBSWY3DPEHPK3PXP" {
		t.Fatalf("open: %q %v", pt, err)
	}
	if _, err := box.Open(ct, []byte("user-2")); !errors.Is(err, ErrDecrypt) {
		t.Fatal("ciphertext must be bound to its row")
	}
	other, _ := NewBox(key, "notification")
	if _, err := other.Open(ct, []byte("user-1")); !errors.Is(err, ErrDecrypt) {
		t.Fatal("ciphertext must be bound to its purpose")
	}
	ct[len(ct)-1] ^= 1
	if _, err := box.Open(ct, []byte("user-1")); !errors.Is(err, ErrDecrypt) {
		t.Fatal("tampered ciphertext must not open")
	}
	if _, err := NewBox([]byte("short"), "x"); err == nil {
		t.Fatal("a short key must be rejected")
	}
	second, _ := box.Seal([]byte("JBSWY3DPEHPK3PXP"), []byte("user-1"))
	first, _ := box.Seal([]byte("JBSWY3DPEHPK3PXP"), []byte("user-1"))
	if string(first) == string(second) {
		t.Fatal("nonce reuse")
	}
}

func TestRBACMatrix(t *testing.T) {
	// The roles table of docs/api/contract.md, as permissions.
	want := map[string]Role{
		PermMeRead: RoleContributor, PermMeWrite: RoleContributor,
		PermNodesRead: RoleAnalyst, PermTargetsRead: RoleAnalyst, PermIncidentsRead: RoleAnalyst, PermAuditRead: RoleAnalyst,
		PermSettingsRead: RoleAnalyst, PermCommunityRead: RoleAnalyst, PermUsersRead: RoleAnalyst,
		PermNodesWrite: RoleOperator, PermTargetsReview: RoleOperator, PermPlansWrite: RoleOperator,
		PermIncidentsWrite: RoleOperator, PermCampaignsWrite: RoleOperator, PermCommunityWrite: RoleOperator,
		PermSchedulerEmergencyStop: RoleOperator,
		PermUsersWrite:             RoleAdministrator, PermSettingsWrite: RoleAdministrator, PermReleasesWrite: RoleAdministrator,
		PermEnrollmentWrite: RoleAdministrator,
		PermRolesWrite:      RoleSuperAdmin, PermSchedulerReset: RoleSuperAdmin, PermKeysRotate: RoleSuperAdmin,
	}
	for perm, min := range want {
		for _, role := range Roles {
			if got, should := role.Can(perm), role.Rank() >= min.Rank(); got != should {
				t.Errorf("%s.Can(%s) = %v, want %v", role, perm, got, should)
			}
		}
	}
	for _, perm := range AllPermissions() {
		if strings.HasSuffix(perm, ".write") && perm != PermMeWrite && perm != PermViewsWrite && RoleAnalyst.Can(perm) {
			t.Errorf("analyst must not hold %s", perm)
		}
	}
	if RoleSuperAdmin.Can("no.such.permission") || Role("root").Can(PermNodesRead) || Role("").Can(PermMeRead) {
		t.Fatal("unknown permissions and roles must grant nothing")
	}
	if !RoleAdministrator.RequiresMFA() || !RoleSuperAdmin.RequiresMFA() || RoleOperator.RequiresMFA() {
		t.Fatal("MFA requirement by role")
	}
	manage := []struct {
		actor, target Role
		ok            bool
	}{
		{RoleAdministrator, RoleOperator, true}, {RoleAdministrator, RoleContributor, true},
		{RoleAdministrator, RoleAdministrator, false}, {RoleAdministrator, RoleSuperAdmin, false},
		{RoleSuperAdmin, RoleSuperAdmin, true}, {RoleOperator, RoleContributor, false}, {RoleAdministrator, Role("x"), false},
	}
	for _, m := range manage {
		if CanManageUser(m.actor, m.target) != m.ok || CanAssignRole(m.actor, m.target) != m.ok {
			t.Errorf("CanManageUser(%s, %s) want %v", m.actor, m.target, m.ok)
		}
	}
}

func TestRedactAndDiff(t *testing.T) {
	in := map[string]any{
		"name": "ops", "password": "hunter2", "new_password": "x", "totp_secret_enc": "abc", "token": "t",
		"config": map[string]any{"url": "https://hooks.example/secret"}, "country_code": "DE",
		"nested": map[string]any{"api_key_hash": "h", "ok": 1, "list": []any{map[string]any{"recovery_codes": []string{"a"}}}},
	}
	b, _ := json.Marshal(Redact(in))
	out := string(b)
	for _, secret := range []string{"hunter2", "abc", "hooks.example", `"h"`, `["a"]`} {
		if strings.Contains(out, secret) {
			t.Fatalf("secret %q survived redaction: %s", secret, out)
		}
	}
	if !strings.Contains(out, `"country_code":"DE"`) || !strings.Contains(out, `"name":"ops"`) {
		t.Fatalf("harmless fields must stay: %s", out)
	}
	d := Diff(map[string]any{"a": 1, "b": "x", "c": []string{"t"}}, map[string]any{"a": 1, "b": "y", "c": []string{"t"}, "d": true})
	if len(d) != 2 || d["b"].(map[string]any)["to"] != "y" || d["d"].(map[string]any)["to"] != true {
		t.Fatalf("diff: %v", d)
	}
}

func TestTOTPMatch(t *testing.T) {
	secret := "JBSWY3DPEHPK3PXP"
	now := time.Unix(1_800_000_015, 0)
	code := func(at time.Time) string {
		c, err := totp.GenerateCodeCustom(secret, at, totpOpts)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	if step, ok := totpMatch(secret, code(now), now); !ok || step != now.Unix()/30 {
		t.Fatalf("current code: %d %v", step, ok)
	}
	if step, ok := totpMatch(secret, " "+code(now.Add(-30*time.Second))+" ", now); !ok || step != now.Unix()/30-1 {
		t.Fatal("previous step must be accepted (clock drift)")
	}
	if _, ok := totpMatch(secret, code(now.Add(-90*time.Second)), now); ok {
		t.Fatal("a code three steps old must be rejected")
	}
	for _, bad := range []string{"", "12345", "1234567", "abcdef"} {
		if _, ok := totpMatch(secret, bad, now); ok {
			t.Fatalf("code %q accepted", bad)
		}
	}
}

func TestTokensAndCodes(t *testing.T) {
	a, b := NewToken(), NewToken()
	if a == b || len(a) != 43 {
		t.Fatalf("tokens: %q %q", a, b)
	}
	if len(HashToken(a)) != 32 {
		t.Fatal("hash length")
	}
	c := NewOneTimeCode()
	if len(c) != 11 || c[5] != '-' || NormalizeCode(" "+strings.ToUpper(c)+" ") != c {
		t.Fatalf("code %q", c)
	}
	if _, err := NormalizeEmail("  Someone@Example.ORG "); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "a", "a@b", "@example.org", "a b@example.org", "a@example.org\r\nBcc: x@y.z", "<a@example.org>"} {
		if _, err := NormalizeEmail(bad); err == nil {
			t.Fatalf("email %q accepted", bad)
		}
	}
}

// fakeSMTP is a minimal SMTP server for one delivery.
func fakeSMTP(t *testing.T) (addr string, received func() string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	var mu sync.Mutex
	var data strings.Builder
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		rd := bufio.NewReader(conn)
		say := func(s string) { conn.Write([]byte(s + "\r\n")) }
		say("220 fake ESMTP")
		inData := false
		for {
			line, err := rd.ReadString('\n')
			if err != nil {
				return
			}
			mu.Lock()
			data.WriteString(line)
			mu.Unlock()
			switch {
			case inData:
				if line == ".\r\n" {
					inData = false
					say("250 queued")
				}
			case strings.HasPrefix(line, "EHLO"):
				say("250 fake")
			case strings.HasPrefix(line, "DATA"):
				inData = true
				say("354 go")
			case strings.HasPrefix(line, "QUIT"):
				say("221 bye")
				return
			default:
				say("250 ok")
			}
		}
	}()
	return ln.Addr().String(), func() string {
		<-done
		mu.Lock()
		defer mu.Unlock()
		return data.String()
	}
}

func TestSMTPMailer(t *testing.T) {
	addr, received := fakeSMTP(t)
	host, port, _ := net.SplitHostPort(addr)
	var p int
	for _, c := range port {
		p = p*10 + int(c-'0')
	}
	m, err := NewSMTPMailer(SMTPOptions{Host: host, Port: p, TLS: "none", From: "NetPulse <noreply@netpulse.example>"})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Send(context.Background(), Message{To: "user@example.org", Subject: "Bestätigung", Text: "line one\nline two\n"}); err != nil {
		t.Fatal(err)
	}
	got := received()
	for _, want := range []string{"MAIL FROM:<noreply@netpulse.example>", "RCPT TO:<user@example.org>", "Subject: =?utf-8?q?Best=C3=A4tigung?=", "line one\r\nline two"} {
		if !strings.Contains(got, want) {
			t.Fatalf("SMTP dialogue lacks %q:\n%s", want, got)
		}
	}
	if err := m.Send(context.Background(), Message{To: "a@example.org\r\nBcc: evil@example.org", Subject: "x"}); err == nil {
		t.Fatal("header injection must be refused")
	}
	if _, err := NewSMTPMailer(SMTPOptions{Host: "h", From: "f@example.org", TLS: "maybe"}); err == nil {
		t.Fatal("unknown TLS mode must be refused")
	}
	creds, _ := NewSMTPMailer(SMTPOptions{Host: host, Port: p, TLS: "none", From: "f@example.org", Username: "u", Password: "p"})
	addr2, _ := fakeSMTP(t)
	h2, p2s, _ := net.SplitHostPort(addr2)
	p2 := 0
	for _, c := range p2s {
		p2 = p2*10 + int(c-'0')
	}
	creds.opt.Host, creds.opt.Port = h2, p2
	if err := creds.Send(context.Background(), Message{To: "a@example.org", Subject: "x"}); err == nil || !strings.Contains(err.Error(), "without TLS") {
		t.Fatalf("credentials must not be sent without TLS, got %v", err)
	}
}

func TestIdentityMFARules(t *testing.T) {
	cases := []struct {
		name  string
		id    Identity
		code  string
		setup bool
	}{
		{"contributor without factor", Identity{Role: RoleContributor, Scope: ScopeWeb}, "", false},
		{"contributor with unverified factor", Identity{Role: RoleContributor, Scope: ScopeWeb, MFAEnabled: true}, "mfa_required", false},
		{"operator without factor in admin", Identity{Role: RoleOperator, Scope: ScopeAdmin}, "", false},
		{"operator with unverified factor", Identity{Role: RoleOperator, Scope: ScopeAdmin, MFAEnabled: true}, "mfa_required", false},
		{"administrator without factor", Identity{Role: RoleAdministrator, Scope: ScopeAdmin}, "mfa_required", true},
		{"super administrator without factor", Identity{Role: RoleSuperAdmin, Scope: ScopeAdmin}, "mfa_required", true},
		{"super administrator unverified", Identity{Role: RoleSuperAdmin, Scope: ScopeAdmin, MFAEnabled: true}, "mfa_required", false},
		{"administrator verified", Identity{Role: RoleAdministrator, Scope: ScopeAdmin, MFAEnabled: true, MFAVerified: true}, "", false},
		{"administrator on the public site without factor", Identity{Role: RoleAdministrator, Scope: ScopeWeb}, "", false},
	}
	for _, tc := range cases {
		err := tc.id.MFAProblem()
		var he *httpx.Error
		got := ""
		if errors.As(err, &he) {
			got = he.Code
		}
		if got != tc.code {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.code)
		}
		if info := tc.id.Info(); info.MFASetupRequired != tc.setup {
			t.Errorf("%s: mfa_setup_required = %v, want %v", tc.name, info.MFASetupRequired, tc.setup)
		}
	}
}
