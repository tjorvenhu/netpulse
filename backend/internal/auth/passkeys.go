package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

// Passkeys (WebAuthn, discoverable credentials).
//
//   - The relying party comes from the site URLs: the website uses the host of
//     PublicURL, the operations center uses the same id when its host is that
//     host or below it, its own host otherwise. "localhost" is no registrable
//     domain, so browsers refuse it as id below it (admin.localhost keeps its
//     own host). A passkey works on the site it was made for
//     (webauthn_credentials.rp_id).
//   - Every ceremony is a row in webauthn_challenges: used once, valid five
//     minutes, bound to its purpose, scope, user and session. It is consumed
//     before the answer is checked, so a failed answer burns it.
//   - Signing in with a passkey requires user verification and counts as both
//     factors. As second factor after a password, presence is enough.
//   - A passkey whose signature counter did not grow is marked
//     (clone_warning_at) and refused from then on.

const (
	passkeyChallengeTTL = 5 * time.Minute
	maxPasskeysPerUser  = 20
	maxPasskeyNameLen   = 64
	maxCredentialBytes  = 64 << 10

	purposeRegister = "register"
	purposeLogin    = "login"
	purposeMFA      = "mfa"
)

// relyingParty is the WebAuthn configuration of one scope.
type relyingParty struct {
	id string
	wa *webauthn.WebAuthn
}

type site struct{ host, origin string }

// parseSite returns host and origin of a site URL that WebAuthn accepts: a
// domain name (no IP address) over https, or localhost over http.
func parseSite(raw string) (site, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" {
		return site{}, false
	}
	host := strings.ToLower(u.Hostname())
	local := host == "localhost" || strings.HasSuffix(host, ".localhost")
	switch {
	case net.ParseIP(host) != nil:
		return site{}, false
	case u.Scheme == "https", u.Scheme == "http" && local:
	default:
		return site{}, false
	}
	return site{host: host, origin: u.Scheme + "://" + strings.ToLower(u.Host)}, true
}

// newRelyingParties builds the relying party of each scope whose site URL
// allows passkeys. A scope without one answers 503 on the passkey routes.
func newRelyingParties(o Options) map[string]*relyingParty {
	out := map[string]*relyingParty{}
	add := func(scope, id, origin string) {
		timeout := webauthn.TimeoutConfig{Timeout: passkeyChallengeTTL, TimeoutUVD: passkeyChallengeTTL}
		wa, err := webauthn.New(&webauthn.Config{
			RPID: id, RPDisplayName: o.BrandName, RPOrigins: []string{origin},
			AttestationPreference: protocol.PreferNoAttestation,
			AuthenticatorSelection: protocol.AuthenticatorSelection{
				ResidentKey: protocol.ResidentKeyRequirementRequired, RequireResidentKey: protocol.ResidentKeyRequired(),
				UserVerification: protocol.VerificationPreferred,
			},
			// The server enforces the expiry itself (webauthn_challenges.expires_at)
			// with the injected clock.
			Timeouts: webauthn.TimeoutsConfig{Login: timeout, Registration: timeout},
		})
		if err == nil {
			out[scope] = &relyingParty{id: id, wa: wa}
		}
	}
	pub, pubOK := parseSite(o.PublicURL)
	adm, admOK := parseSite(o.AdminURL)
	if pubOK {
		add(ScopeWeb, pub.host, pub.origin)
	}
	if admOK {
		id := adm.host
		below := strings.HasSuffix(adm.host, "."+pub.host) && pub.host != "localhost"
		if pubOK && (adm.host == pub.host || below) {
			id = pub.host
		}
		add(ScopeAdmin, id, adm.origin)
	}
	return out
}

var errNoRelyingParty = httpx.Unavailable("Passkeys need the site URL of this area (NETPULSE_PUBLIC_URL or NETPULSE_ADMIN_URL) with a domain name over https.")

func (s *Service) relyingParty(scope string) (*relyingParty, error) {
	rp := s.rps[scope]
	if rp == nil {
		return nil, errNoRelyingParty
	}
	return rp, nil
}

// PasskeySite returns the relying party id passkeys of the scope are made
// for, or "" when passkeys are not available there.
func (s *Service) PasskeySite(scope string) string {
	if rp := s.rps[scope]; rp != nil {
		return rp.id
	}
	return ""
}

// ---------------------------------------------------------------------------
// Contract types
// ---------------------------------------------------------------------------

// Passkey is one passkey of the signed-in user.
type Passkey struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Site is the domain the passkey was made for. UsableHere tells whether
	// it works on the site of the current session.
	Site       string   `json:"site"`
	UsableHere bool     `json:"usable_here"`
	Transports []string `json:"transports"`
	// Synced: the authenticator reported that the key is backed up (a
	// passkey of a password manager or platform account).
	Synced     bool           `json:"synced"`
	CreatedAt  contract.Time  `json:"created_at"`
	LastUsedAt *contract.Time `json:"last_used_at"`
	// CloneWarningAt is set when the passkey answered with a signature
	// counter that did not grow. It cannot be used any more.
	CloneWarningAt *contract.Time `json:"clone_warning_at"`
}

// PasskeyOptions starts a ceremony in the browser. PublicKey is the
// PublicKeyCredentialCreationOptionsJSON or RequestOptionsJSON of WebAuthn
// Level 3 (binary values base64url); the client passes it to
// navigator.credentials. ChallengeID goes back with the answer.
type PasskeyOptions struct {
	ChallengeID string          `json:"challenge_id"`
	PublicKey   json.RawMessage `json:"public_key"`
	ExpiresAt   contract.Time   `json:"expires_at"`
}

// PasskeyRegisterBegin is the body of POST /auth/passkeys/register/begin.
type PasskeyRegisterBegin struct {
	Password string `json:"password"`
}

// PasskeyRegisterFinish is the body of POST /auth/passkeys/register/finish.
// Credential is the PublicKeyCredential as JSON (toJSON()).
type PasskeyRegisterFinish struct {
	ChallengeID string          `json:"challenge_id"`
	Name        string          `json:"name"`
	Credential  json.RawMessage `json:"credential"`
}

// PasskeyRegistered answers a registration. RecoveryCodes are set when the
// passkey is the first second factor of the account; they are shown once.
type PasskeyRegistered struct {
	Passkey       Passkey              `json:"passkey"`
	RecoveryCodes []string             `json:"recovery_codes"`
	Session       contract.SessionInfo `json:"session"`
}

// PasskeyAssertion is the answer of the browser to a sign-in or
// second-factor challenge.
type PasskeyAssertion struct {
	ChallengeID string          `json:"challenge_id"`
	Credential  json.RawMessage `json:"credential"`
}

// PasskeyRename is the body of PATCH /auth/passkeys/{id}.
type PasskeyRename struct {
	Name string `json:"name"`
}

// PasskeyDelete is the body of DELETE /auth/passkeys/{id}.
type PasskeyDelete struct {
	Password string `json:"password"`
}

// MFAStatus tells which second factors the account has.
type MFAStatus struct {
	TOTP bool `json:"totp"`
	// Passkeys counts all passkeys, PasskeysHere those that work on the site
	// of the current session.
	Passkeys      int `json:"passkeys"`
	PasskeysHere  int `json:"passkeys_here"`
	RecoveryCodes int `json:"recovery_codes"`
	// PasskeySite is the domain passkeys of this site are made for, "" when
	// the server cannot offer passkeys here.
	PasskeySite string `json:"passkey_site"`
	// Required: the role needs a second factor.
	Required bool `json:"required"`
}

// MFAEnabledSQL is the condition "the user u has a second factor": TOTP or
// at least one passkey. Queries that report mfa_enabled use it.
const MFAEnabledSQL = `(u.totp_enabled_at IS NOT NULL OR EXISTS (SELECT 1 FROM webauthn_credentials wc WHERE wc.user_id = u.id))`

// ---------------------------------------------------------------------------
// Storage
// ---------------------------------------------------------------------------

type waUser struct {
	id    uuid.UUID
	email string
	name  string
	creds []webauthn.Credential
}

func (u *waUser) WebAuthnID() []byte { return u.id[:] }
func (u *waUser) WebAuthnName() string {
	return u.email
}
func (u *waUser) WebAuthnDisplayName() string {
	if u.name != "" {
		return u.name
	}
	return u.email
}
func (u *waUser) WebAuthnCredentials() []webauthn.Credential { return u.creds }

type passkeyRow struct {
	id           uuid.UUID
	cred         webauthn.Credential
	cloneWarning *time.Time
}

func credentialFlags(up, uv, be, bs bool) webauthn.CredentialFlags {
	var f protocol.AuthenticatorFlags
	for _, b := range []struct {
		on   bool
		flag protocol.AuthenticatorFlags
	}{{up, protocol.FlagUserPresent}, {uv, protocol.FlagUserVerified}, {be, protocol.FlagBackupEligible}, {bs, protocol.FlagBackupState}} {
		if b.on {
			f |= b.flag
		}
	}
	return webauthn.NewCredentialFlags(f)
}

// loadPasskeys returns the passkeys of a user for one relying party.
func loadPasskeys(ctx context.Context, q Querier, userID uuid.UUID, rpID string) ([]passkeyRow, error) {
	rows, err := q.Query(ctx, `SELECT id, credential_id, public_key, sign_count, transports, aaguid, attestation_type, attestation_format,
			attachment, user_present, user_verified, backup_eligible, backup_state, clone_warning_at
		FROM webauthn_credentials WHERE user_id = $1 AND rp_id = $2 ORDER BY created_at, id`, userID, rpID)
	if err != nil {
		return nil, fmt.Errorf("auth: load passkeys: %w", err)
	}
	defer rows.Close()
	var out []passkeyRow
	for rows.Next() {
		var (
			p                  passkeyRow
			count              int64
			transports         []string
			attachment         string
			up, uv, be, bs     bool
			attType, attFormat string
		)
		if err := rows.Scan(&p.id, &p.cred.ID, &p.cred.PublicKey, &count, &transports, &p.cred.Authenticator.AAGUID, &attType, &attFormat,
			&attachment, &up, &uv, &be, &bs, &p.cloneWarning); err != nil {
			return nil, fmt.Errorf("auth: scan passkey: %w", err)
		}
		p.cred.AttestationType, p.cred.AttestationFormat = attType, attFormat
		p.cred.Authenticator.SignCount = uint32(count)
		p.cred.Authenticator.Attachment = protocol.AuthenticatorAttachment(attachment)
		for _, t := range transports {
			p.cred.Transport = append(p.cred.Transport, protocol.AuthenticatorTransport(t))
		}
		p.cred.Flags = credentialFlags(up, uv, be, bs)
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Service) waUserOf(ctx context.Context, q Querier, userID uuid.UUID, rpID string) (*waUser, []passkeyRow, error) {
	u := &waUser{id: userID}
	if err := q.QueryRow(ctx, `SELECT email::text, display_name FROM users WHERE id = $1 AND deleted_at IS NULL`, userID).Scan(&u.email, &u.name); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil, errNoSession
		}
		return nil, nil, fmt.Errorf("auth: load user: %w", err)
	}
	rows, err := loadPasskeys(ctx, q, userID, rpID)
	if err != nil {
		return nil, nil, err
	}
	for _, r := range rows {
		u.creds = append(u.creds, r.cred)
	}
	return u, rows, nil
}

var errBadChallenge = httpx.Validation("The passkey request expired or was used already. Start again.",
	httpx.Field("challenge_id", "is unknown, expired or used"))

// storeChallenge keeps the session data of a started ceremony and prunes
// rows that expired more than an hour ago.
func (s *Service) storeChallenge(ctx context.Context, purpose, scope string, userID, sessionID *uuid.UUID, sd *webauthn.SessionData) (uuid.UUID, time.Time, error) {
	now := s.now()
	if _, err := s.pool.Exec(ctx, `DELETE FROM webauthn_challenges WHERE expires_at < $1`, now.Add(-time.Hour)); err != nil {
		return uuid.Nil, time.Time{}, fmt.Errorf("auth: prune challenges: %w", err)
	}
	data, err := json.Marshal(sd)
	if err != nil {
		return uuid.Nil, time.Time{}, fmt.Errorf("auth: encode challenge: %w", err)
	}
	id, err := uuid.NewV7()
	if err != nil {
		return uuid.Nil, time.Time{}, fmt.Errorf("auth: challenge id: %w", err)
	}
	expires := now.Add(passkeyChallengeTTL)
	if _, err := s.pool.Exec(ctx, `INSERT INTO webauthn_challenges (id, purpose, scope, user_id, session_id, data, created_at, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`, id, purpose, scope, userID, sessionID, data, now, expires); err != nil {
		return uuid.Nil, time.Time{}, fmt.Errorf("auth: store challenge: %w", err)
	}
	return id, expires, nil
}

// consumeChallenge marks a challenge as used and returns its session data.
// It commits on its own: a challenge is gone even when the answer fails.
func (s *Service) consumeChallenge(ctx context.Context, rawID, purpose, scope string, userID, sessionID *uuid.UUID) (*webauthn.SessionData, error) {
	id, err := uuid.Parse(strings.TrimSpace(rawID))
	if err != nil {
		return nil, errBadChallenge
	}
	var data []byte
	err = s.pool.QueryRow(ctx, `UPDATE webauthn_challenges SET used_at = $2
		WHERE id = $1 AND used_at IS NULL AND expires_at > $2 AND purpose = $3 AND scope = $4
		  AND user_id IS NOT DISTINCT FROM $5 AND session_id IS NOT DISTINCT FROM $6
		RETURNING data`, id, s.now(), purpose, scope, userID, sessionID).Scan(&data)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errBadChallenge
	}
	if err != nil {
		return nil, fmt.Errorf("auth: use challenge: %w", err)
	}
	var sd webauthn.SessionData
	if err := json.Unmarshal(data, &sd); err != nil {
		return nil, fmt.Errorf("auth: decode challenge: %w", err)
	}
	return &sd, nil
}

func (s *Service) options(id uuid.UUID, expires time.Time, v any) (*PasskeyOptions, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("auth: encode passkey options: %w", err)
	}
	return &PasskeyOptions{ChallengeID: id.String(), PublicKey: raw, ExpiresAt: contract.T(expires)}, nil
}

func cleanPasskeyName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "Passkey", nil
	}
	if utf8.RuneCountInString(name) > maxPasskeyNameLen || strings.ContainsFunc(name, unicode.IsControl) {
		return "", httpx.Validation("The name is not valid.", httpx.Field("name", "must have 1 to 64 characters on one line"))
	}
	return name, nil
}

func (s *Service) passkeyThrottle(userID uuid.UUID) error {
	if d := s.limiter.Allow("passkey|"+userID.String(), 10, 10*time.Minute); !d.Allowed {
		return httpx.RateLimited(d.ResetSec())
	}
	return nil
}

// checkPassword verifies the password of the identity's account. A failure
// is audited with the given phase.
func (s *Service) checkPassword(ctx context.Context, id *Identity, password, phase string, ip netip.Addr) error {
	var hash *string
	if err := s.pool.QueryRow(ctx, `SELECT password_hash FROM users WHERE id = $1`, id.UserID).Scan(&hash); err != nil {
		return fmt.Errorf("auth: load user: %w", err)
	}
	stored := s.dummyHash
	if hash != nil {
		stored = *hash
	}
	ok := false
	if len(password) <= 4*MaxPasswordLen {
		ok, _, _ = VerifyPassword(password, stored)
	}
	if !ok || hash == nil {
		s.auditBestEffort(ctx, AuditEntry{ActorType: ActorUser, ActorID: &id.UserID, ActorLabel: id.Email, Action: "auth.passkey_failed",
			EntityType: "user", EntityID: id.UserID.String(), IP: ip, Details: map[string]any{"phase": phase, "reason": "password"}})
		return httpx.Validation("The password is wrong.", httpx.Field("password", "does not match"))
	}
	return nil
}

// passkeySelect reads Passkey rows. $1 is the relying party id of the
// session's site.
const passkeySelect = `SELECT id, name, rp_id, rp_id = $1, transports, backup_state, created_at, last_used_at, clone_warning_at
	FROM webauthn_credentials`

func scanPasskey(row pgx.Row) (Passkey, error) {
	var p Passkey
	var id uuid.UUID
	err := row.Scan(&id, &p.Name, &p.Site, &p.UsableHere, &p.Transports, &p.Synced, &p.CreatedAt, &p.LastUsedAt, &p.CloneWarningAt)
	p.ID = id.String()
	if p.Transports == nil {
		p.Transports = []string{}
	}
	return p, err
}

// ---------------------------------------------------------------------------
// Management
// ---------------------------------------------------------------------------

// ListPasskeys returns the passkeys of the identity's account, oldest first.
func (s *Service) ListPasskeys(ctx context.Context, id *Identity) ([]Passkey, error) {
	rows, err := s.pool.Query(ctx, passkeySelect+` WHERE user_id = $2 ORDER BY created_at, id LIMIT 100`, s.PasskeySite(id.Scope), id.UserID)
	if err != nil {
		return nil, fmt.Errorf("auth: list passkeys: %w", err)
	}
	defer rows.Close()
	out := []Passkey{}
	for rows.Next() {
		p, err := scanPasskey(rows)
		if err != nil {
			return nil, fmt.Errorf("auth: scan passkey: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// MFAStatus reports the second factors of the identity's account.
func (s *Service) MFAStatus(ctx context.Context, id *Identity) (MFAStatus, error) {
	st := MFAStatus{PasskeySite: s.PasskeySite(id.Scope), Required: id.Role.RequiresMFA()}
	err := s.pool.QueryRow(ctx, `SELECT u.totp_enabled_at IS NOT NULL, cardinality(u.recovery_codes_hash),
			(SELECT count(*) FROM webauthn_credentials w WHERE w.user_id = u.id),
			(SELECT count(*) FROM webauthn_credentials w WHERE w.user_id = u.id AND w.rp_id = $2 AND w.clone_warning_at IS NULL)
		FROM users u WHERE u.id = $1`, id.UserID, st.PasskeySite).Scan(&st.TOTP, &st.RecoveryCodes, &st.Passkeys, &st.PasskeysHere)
	if err != nil {
		return st, fmt.Errorf("auth: mfa status: %w", err)
	}
	if st.PasskeySite == "" {
		st.PasskeysHere = 0
	}
	return st, nil
}

// RenamePasskey changes the name of an own passkey.
func (s *Service) RenamePasskey(ctx context.Context, id *Identity, passkeyID uuid.UUID, name string, ip netip.Addr) (Passkey, error) {
	var p Passkey
	name, err := cleanPasskeyName(name)
	if err != nil {
		return p, err
	}
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		var old string
		err := tx.QueryRow(ctx, `SELECT name FROM webauthn_credentials WHERE id = $1 AND user_id = $2 FOR UPDATE`, passkeyID, id.UserID).Scan(&old)
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.NotFound("Passkey")
		}
		if err != nil {
			return fmt.Errorf("auth: load passkey: %w", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE webauthn_credentials SET name = $2 WHERE id = $1`, passkeyID, name); err != nil {
			return fmt.Errorf("auth: rename passkey: %w", err)
		}
		if p, err = scanPasskey(tx.QueryRow(ctx, passkeySelect+` WHERE id = $2`, s.PasskeySite(id.Scope), passkeyID)); err != nil {
			return fmt.Errorf("auth: load passkey: %w", err)
		}
		return WriteAudit(ctx, tx, AuditEntry{ActorType: ActorUser, ActorID: &id.UserID, ActorLabel: id.Email, Action: "auth.passkey_renamed",
			EntityType: "user", EntityID: id.UserID.String(), IP: ip,
			Details: map[string]any{"passkey_id": passkeyID.String(), "name": map[string]any{"from": old, "to": name}}})
	})
	return p, err
}

// DeletePasskey removes an own passkey after the password. When it was the
// last second factor, the recovery codes go with it and every other session
// ends; roles that require a second factor cannot remove their last one. It
// returns a new session token when the session changed, "" otherwise.
func (s *Service) DeletePasskey(ctx context.Context, id *Identity, passkeyID uuid.UUID, password string, ip netip.Addr) (string, error) {
	if err := s.passkeyThrottle(id.UserID); err != nil {
		return "", err
	}
	if err := s.checkPassword(ctx, id, password, "delete", ip); err != nil {
		return "", err
	}
	var token string
	var last bool
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var totp bool
		if err := tx.QueryRow(ctx, `SELECT totp_enabled_at IS NOT NULL FROM users WHERE id = $1 FOR UPDATE`, id.UserID).Scan(&totp); err != nil {
			return fmt.Errorf("auth: lock user: %w", err)
		}
		var name string
		err := tx.QueryRow(ctx, `DELETE FROM webauthn_credentials WHERE id = $1 AND user_id = $2 RETURNING name`, passkeyID, id.UserID).Scan(&name)
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.NotFound("Passkey")
		}
		if err != nil {
			return fmt.Errorf("auth: delete passkey: %w", err)
		}
		var left int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM webauthn_credentials WHERE user_id = $1`, id.UserID).Scan(&left); err != nil {
			return fmt.Errorf("auth: count passkeys: %w", err)
		}
		last = !totp && left == 0
		if last {
			if id.Role.RequiresMFA() {
				return httpx.Conflict("This role requires a second factor. Add another passkey or an authenticator app first.")
			}
			if _, err := tx.Exec(ctx, `UPDATE users SET recovery_codes_hash = '{}', updated_at = $2 WHERE id = $1`, id.UserID, s.now()); err != nil {
				return fmt.Errorf("auth: clear recovery codes: %w", err)
			}
			if err := s.RevokeAllSessions(ctx, tx, id.UserID, id.SessionID); err != nil {
				return err
			}
			if token, err = s.rotateSession(ctx, tx, id.SessionID, false); err != nil {
				return err
			}
		}
		return WriteAudit(ctx, tx, AuditEntry{ActorType: ActorUser, ActorID: &id.UserID, ActorLabel: id.Email, Action: "auth.passkey_deleted",
			EntityType: "user", EntityID: id.UserID.String(), IP: ip,
			Details: map[string]any{"passkey_id": passkeyID.String(), "name": name, "last_factor": last}})
	})
	if err != nil {
		return "", err
	}
	if last {
		id.MFAEnabled, id.MFAVerified = false, false
	}
	return token, nil
}

// ---------------------------------------------------------------------------
// Registration
// ---------------------------------------------------------------------------

// sessionMayManage refuses a session that has a factor it did not present, or
// a pending password change.
func sessionMayManage(id *Identity) error {
	if id.MustChangePassword {
		return httpx.PasswordChangeRequired()
	}
	if id.MFAEnabled && !id.MFAVerified {
		return id.MFAProblem()
	}
	return nil
}

// BeginPasskeyRegistration checks the password and starts the creation of a
// passkey for the site of the session.
func (s *Service) BeginPasskeyRegistration(ctx context.Context, id *Identity, password string, ip netip.Addr) (*PasskeyOptions, error) {
	rp, err := s.relyingParty(id.Scope)
	if err != nil {
		return nil, err
	}
	if err := sessionMayManage(id); err != nil {
		return nil, err
	}
	if err := s.passkeyThrottle(id.UserID); err != nil {
		return nil, err
	}
	if err := s.checkPassword(ctx, id, password, "register", ip); err != nil {
		return nil, err
	}
	var total int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM webauthn_credentials WHERE user_id = $1`, id.UserID).Scan(&total); err != nil {
		return nil, fmt.Errorf("auth: count passkeys: %w", err)
	}
	if total >= maxPasskeysPerUser {
		return nil, httpx.Conflict(fmt.Sprintf("An account can hold at most %d passkeys. Delete one first.", maxPasskeysPerUser))
	}
	user, _, err := s.waUserOf(ctx, s.pool, id.UserID, rp.id)
	if err != nil {
		return nil, err
	}
	creation, sd, err := rp.wa.BeginRegistration(user,
		webauthn.WithExclusions(webauthn.Credentials(user.creds).CredentialDescriptors()),
		webauthn.WithResidentKeyRequirement(protocol.ResidentKeyRequirementRequired))
	if err != nil {
		return nil, fmt.Errorf("auth: begin passkey registration: %w", err)
	}
	cid, expires, err := s.storeChallenge(ctx, purposeRegister, id.Scope, &id.UserID, &id.SessionID, sd)
	if err != nil {
		return nil, err
	}
	return s.options(cid, expires, creation.Response)
}

var errPasskeyInvalid = httpx.Validation("The passkey could not be verified. Try again.", httpx.Field("credential", "was not accepted"))

func (s *Service) passkeyFailed(ctx context.Context, userID *uuid.UUID, label, phase string, ip netip.Addr, cause error) {
	e := AuditEntry{ActorType: ActorSystem, Action: "auth.passkey_failed", IP: ip, Details: map[string]any{"phase": phase}}
	if userID != nil {
		e.ActorType, e.ActorID, e.ActorLabel, e.EntityType, e.EntityID = ActorUser, userID, label, "user", userID.String()
	}
	s.auditBestEffort(ctx, e)
	var pe *protocol.Error
	if errors.As(cause, &pe) {
		s.log.Info("passkey not accepted", "phase", phase, "reason", pe.Details, "info", pe.DevInfo)
	} else if cause != nil {
		s.log.Info("passkey not accepted", "phase", phase, "error", cause)
	}
}

// FinishPasskeyRegistration verifies the answer of the authenticator and
// stores the passkey. When it is the first second factor of the account,
// recovery codes are created, the other sessions end and the session counts
// as verified (with a new token, returned as token).
func (s *Service) FinishPasskeyRegistration(ctx context.Context, id *Identity, in PasskeyRegisterFinish, ip netip.Addr) (*PasskeyRegistered, string, error) {
	rp, err := s.relyingParty(id.Scope)
	if err != nil {
		return nil, "", err
	}
	if err := sessionMayManage(id); err != nil {
		return nil, "", err
	}
	name, err := cleanPasskeyName(in.Name)
	if err != nil {
		return nil, "", err
	}
	if len(in.Credential) == 0 || len(in.Credential) > maxCredentialBytes {
		return nil, "", errPasskeyInvalid
	}
	sd, err := s.consumeChallenge(ctx, in.ChallengeID, purposeRegister, id.Scope, &id.UserID, &id.SessionID)
	if err != nil {
		return nil, "", err
	}
	parsed, err := protocol.ParseCredentialCreationResponseBytes(in.Credential)
	if err != nil {
		s.passkeyFailed(ctx, &id.UserID, id.Email, "register", ip, err)
		return nil, "", errPasskeyInvalid
	}
	user, _, err := s.waUserOf(ctx, s.pool, id.UserID, rp.id)
	if err != nil {
		return nil, "", err
	}
	cred, err := rp.wa.CreateCredential(user, *sd, parsed)
	if err != nil {
		s.passkeyFailed(ctx, &id.UserID, id.Email, "register", ip, err)
		return nil, "", errPasskeyInvalid
	}
	out := &PasskeyRegistered{RecoveryCodes: []string{}}
	var token string
	pid, err := uuid.NewV7()
	if err != nil {
		return nil, "", fmt.Errorf("auth: passkey id: %w", err)
	}
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		var hadFactor bool
		if err := tx.QueryRow(ctx, `SELECT `+MFAEnabledSQL+` FROM users u WHERE u.id = $1 FOR UPDATE`, id.UserID).Scan(&hadFactor); err != nil {
			return fmt.Errorf("auth: lock user: %w", err)
		}
		var total int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM webauthn_credentials WHERE user_id = $1`, id.UserID).Scan(&total); err != nil {
			return fmt.Errorf("auth: count passkeys: %w", err)
		}
		if total >= maxPasskeysPerUser {
			return httpx.Conflict(fmt.Sprintf("An account can hold at most %d passkeys. Delete one first.", maxPasskeysPerUser))
		}
		transports := make([]string, 0, len(cred.Transport))
		for _, t := range cred.Transport {
			transports = append(transports, string(t))
		}
		tag, err := tx.Exec(ctx, `INSERT INTO webauthn_credentials (id, user_id, credential_id, public_key, sign_count, transports, name, created_at,
				rp_id, aaguid, attestation_type, attestation_format, attachment, user_present, user_verified, backup_eligible, backup_state)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17)
			ON CONFLICT (credential_id) DO NOTHING`,
			pid, id.UserID, cred.ID, cred.PublicKey, int64(cred.Authenticator.SignCount), transports, name, s.now(),
			rp.id, cred.Authenticator.AAGUID, cred.AttestationType, cred.AttestationFormat, string(cred.Authenticator.Attachment),
			cred.Flags.UserPresent, cred.Flags.UserVerified, cred.Flags.BackupEligible, cred.Flags.BackupState)
		if err != nil {
			return fmt.Errorf("auth: store passkey: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return httpx.Conflict("This passkey is registered already.")
		}
		if !hadFactor {
			codes, hashes := s.newRecoveryCodes()
			out.RecoveryCodes = codes
			if _, err := tx.Exec(ctx, `UPDATE users SET recovery_codes_hash = $2, updated_at = $3 WHERE id = $1`, id.UserID, hashes, s.now()); err != nil {
				return fmt.Errorf("auth: store recovery codes: %w", err)
			}
			// Other sessions were opened without a factor: end them.
			if err := s.RevokeAllSessions(ctx, tx, id.UserID, id.SessionID); err != nil {
				return err
			}
			if token, err = s.rotateSession(ctx, tx, id.SessionID, true); err != nil {
				return err
			}
		}
		if out.Passkey, err = scanPasskey(tx.QueryRow(ctx, passkeySelect+` WHERE id = $2`, rp.id, pid)); err != nil {
			return fmt.Errorf("auth: load passkey: %w", err)
		}
		return WriteAudit(ctx, tx, AuditEntry{ActorType: ActorUser, ActorID: &id.UserID, ActorLabel: id.Email, Action: "auth.passkey_registered",
			EntityType: "user", EntityID: id.UserID.String(), IP: ip,
			Details: map[string]any{"passkey_id": pid.String(), "name": name, "site": rp.id, "first_factor": !hadFactor, "synced": cred.Flags.BackupState}})
	})
	if err != nil {
		return nil, "", err
	}
	if token != "" {
		id.MFAEnabled, id.MFAVerified = true, true
	}
	out.Session = id.Info()
	return out, token, nil
}

// ---------------------------------------------------------------------------
// Assertions
// ---------------------------------------------------------------------------

// errCloned carries the passkey that answered with a counter that did not
// grow, so that the caller can mark it after the transaction rolled back.
type errCloned struct{ id uuid.UUID }

func (e errCloned) Error() string { return "auth: passkey signature counter did not grow" }

func (s *Service) markCloned(ctx context.Context, err error, userID *uuid.UUID, label string, ip netip.Addr) {
	var c errCloned
	if !errors.As(err, &c) {
		return
	}
	if _, err := s.pool.Exec(context.WithoutCancel(ctx), `UPDATE webauthn_credentials SET clone_warning_at = COALESCE(clone_warning_at, $2) WHERE id = $1`,
		c.id, s.now()); err != nil {
		s.log.Error("passkey clone mark failed", "error", err)
	}
	e := AuditEntry{ActorType: ActorSystem, Action: "auth.passkey_clone_warning", IP: ip, Details: map[string]any{"passkey_id": c.id.String()}}
	if userID != nil {
		e.ActorType, e.ActorID, e.ActorLabel, e.EntityType, e.EntityID = ActorUser, userID, label, "user", userID.String()
	}
	s.auditBestEffort(ctx, e)
}

// usePasskey checks what the library returned, refuses marked and cloned
// passkeys and stores the new counter, flags and use time.
func (s *Service) usePasskey(ctx context.Context, q Querier, rows []passkeyRow, cred *webauthn.Credential) (uuid.UUID, error) {
	var row *passkeyRow
	for i := range rows {
		if string(rows[i].cred.ID) == string(cred.ID) {
			row = &rows[i]
		}
	}
	if row == nil {
		return uuid.Nil, errPasskeyInvalid
	}
	if row.cloneWarning != nil {
		return row.id, httpx.Forbidden("This passkey was blocked because it may have been copied. Use another factor and delete it.")
	}
	if cred.Authenticator.CloneWarning {
		return row.id, errCloned{id: row.id}
	}
	_, err := q.Exec(ctx, `UPDATE webauthn_credentials SET sign_count = $2, backup_state = $3, user_verified = $4, last_used_at = $5
		WHERE id = $1`, row.id, int64(cred.Authenticator.SignCount), cred.Flags.BackupState, cred.Flags.UserVerified, s.now())
	if err != nil {
		return row.id, fmt.Errorf("auth: update passkey: %w", err)
	}
	return row.id, nil
}

// BeginPasskeyLogin starts a sign-in with a discoverable passkey. The
// browser offers the passkeys it holds for the site; user verification is
// required, so the passkey replaces password and second factor.
func (s *Service) BeginPasskeyLogin(ctx context.Context, scope, rateKey string) (*PasskeyOptions, error) {
	rp, err := s.relyingParty(scope)
	if err != nil {
		return nil, err
	}
	if d := s.limiter.Allow("passkey-begin|"+rateKey, 30, time.Minute); !d.Allowed {
		return nil, httpx.RateLimited(d.ResetSec())
	}
	assertion, sd, err := rp.wa.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		return nil, fmt.Errorf("auth: begin passkey login: %w", err)
	}
	cid, expires, err := s.storeChallenge(ctx, purposeLogin, scope, nil, nil, sd)
	if err != nil {
		return nil, err
	}
	return s.options(cid, expires, assertion.Response)
}

// PasskeyLoginInput is one sign-in with a passkey.
type PasskeyLoginInput struct {
	Assertion PasskeyAssertion
	Scope     string
	IP        netip.Addr
	UserAgent string
	RateKey   string
}

var errPasskeyLogin = httpx.Unauthenticated("The passkey could not be verified, or it is not registered for this site.")

// FinishPasskeyLogin verifies a discoverable assertion and opens a session
// whose second factor counts as presented. The per-address login limit of
// password sign-ins applies.
func (s *Service) FinishPasskeyLogin(ctx context.Context, in PasskeyLoginInput) (*LoginResult, error) {
	rp, err := s.relyingParty(in.Scope)
	if err != nil {
		return nil, err
	}
	if d := s.limiter.Allow("login|"+in.RateKey, s.opt.LoginPerIPPerMin, time.Minute); !d.Allowed {
		return nil, httpx.RateLimited(d.ResetSec())
	}
	if len(in.Assertion.Credential) == 0 || len(in.Assertion.Credential) > maxCredentialBytes {
		return nil, errPasskeyLogin
	}
	sd, err := s.consumeChallenge(ctx, in.Assertion.ChallengeID, purposeLogin, in.Scope, nil, nil)
	if err != nil {
		return nil, err
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes(in.Assertion.Credential)
	if err != nil {
		s.passkeyFailed(ctx, nil, "", "login", in.IP, err)
		return nil, errPasskeyLogin
	}
	var userID uuid.UUID
	err = s.pool.QueryRow(ctx, `SELECT user_id FROM webauthn_credentials WHERE credential_id = $1 AND rp_id = $2`, []byte(parsed.RawID), rp.id).Scan(&userID)
	if errors.Is(err, pgx.ErrNoRows) {
		s.passkeyFailed(ctx, nil, "", "login", in.IP, errors.New("unknown credential"))
		return nil, errPasskeyLogin
	}
	if err != nil {
		return nil, fmt.Errorf("auth: find passkey: %w", err)
	}
	u, err := scanUser(s.pool.QueryRow(ctx, `SELECT `+userColumns+` FROM users u WHERE u.id = $1 AND u.deleted_at IS NULL`, userID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errPasskeyLogin
	}
	if err != nil {
		return nil, fmt.Errorf("auth: load user: %w", err)
	}
	user, rows, err := s.waUserOf(ctx, s.pool, userID, rp.id)
	if err != nil {
		return nil, err
	}
	_, cred, err := rp.wa.ValidatePasskeyLogin(func(_, handle []byte) (webauthn.User, error) {
		if string(handle) != string(userID[:]) {
			return nil, errors.New("user handle does not belong to the credential")
		}
		return user, nil
	}, *sd, parsed)
	if err != nil {
		s.passkeyFailed(ctx, &userID, u.Email, "login", in.IP, err)
		return nil, errPasskeyLogin
	}
	switch {
	case u.Status == "disabled":
		s.auditBestEffort(ctx, AuditEntry{ActorType: ActorUser, ActorID: &u.ID, ActorLabel: u.Email, Action: "auth.login_failed",
			EntityType: "user", EntityID: u.ID.String(), IP: in.IP, Details: map[string]any{"reason": "disabled", "scope": in.Scope, "method": "passkey"}})
		return nil, errPasskeyLogin
	case u.Status == "pending_verification":
		return nil, httpx.Forbidden("Confirm your email address first. Use the link in the verification mail.")
	case in.Scope == ScopeAdmin && !u.Role.AtLeast(RoleAnalyst):
		s.auditBestEffort(ctx, AuditEntry{ActorType: ActorUser, ActorID: &u.ID, ActorLabel: u.Email, Action: "auth.login_failed",
			EntityType: "user", EntityID: u.ID.String(), IP: in.IP, Details: map[string]any{"reason": "role_not_allowed", "scope": in.Scope, "method": "passkey"}})
		return nil, httpx.Forbidden("This account has no access to the operations center.")
	}
	var res LoginResult
	now := s.now()
	after := func() {}
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		pid, err := s.usePasskey(ctx, tx, rows, cred)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE users SET last_login_at = $2 WHERE id = $1`, u.ID, now); err != nil {
			return fmt.Errorf("auth: update login state: %w", err)
		}
		token, sid, expires, err := s.createSession(ctx, tx, u.ID, in.Scope, in.IP, in.UserAgent)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE sessions SET mfa_verified = true WHERE id = $1`, sid); err != nil {
			return fmt.Errorf("auth: verify session: %w", err)
		}
		res.Token = token
		res.Identity = &Identity{UserID: u.ID, Email: u.Email, DisplayName: u.DisplayName, Role: u.Role, Locale: u.Locale,
			MFAEnabled: true, MFAVerified: true, MustChangePassword: u.MustChangePassword, SessionID: sid, Scope: in.Scope,
			ExpiresAt: expires, AbsoluteExpiresAt: expires}
		if idle, _ := s.lifetimes(in.Scope); now.Add(idle).Before(expires) {
			res.Identity.ExpiresAt = now.Add(idle)
		}
		if after, err = s.signedIn(ctx, tx, u.ID, u.Email, in.IP); err != nil {
			return err
		}
		return WriteAudit(ctx, tx, AuditEntry{ActorType: ActorUser, ActorID: &u.ID, ActorLabel: u.Email, Action: "auth.login",
			EntityType: "user", EntityID: u.ID.String(), IP: in.IP,
			Details: map[string]any{"scope": in.Scope, "session_id": sid.String(), "method": "passkey", "passkey_id": pid.String()}})
	})
	if err != nil {
		s.markCloned(ctx, err, &u.ID, u.Email, in.IP)
		var c errCloned
		if errors.As(err, &c) {
			return nil, errPasskeyLogin
		}
		return nil, err
	}
	after()
	return &res, nil
}

// BeginPasskeyMFA starts the use of a passkey as second factor of the
// session (after a password), or as proof for a change that needs one.
func (s *Service) BeginPasskeyMFA(ctx context.Context, id *Identity) (*PasskeyOptions, error) {
	rp, err := s.relyingParty(id.Scope)
	if err != nil {
		return nil, err
	}
	if err := s.mfaThrottle(id.UserID); err != nil {
		return nil, err
	}
	user, rows, err := s.waUserOf(ctx, s.pool, id.UserID, rp.id)
	if err != nil {
		return nil, err
	}
	var allow []protocol.CredentialDescriptor
	for _, r := range rows {
		if r.cloneWarning == nil {
			allow = append(allow, r.cred.Descriptor())
		}
	}
	if len(allow) == 0 {
		return nil, httpx.Conflict("No passkey of this account works on this site. Use the code of your authenticator app or a recovery code.")
	}
	assertion, sd, err := rp.wa.BeginLogin(user, webauthn.WithAllowedCredentials(allow), webauthn.WithUserVerification(protocol.VerificationPreferred))
	if err != nil {
		return nil, fmt.Errorf("auth: begin passkey check: %w", err)
	}
	cid, expires, err := s.storeChallenge(ctx, purposeMFA, id.Scope, &id.UserID, &id.SessionID, sd)
	if err != nil {
		return nil, err
	}
	return s.options(cid, expires, assertion.Response)
}

// checkPasskeyAssertion verifies an answer to BeginPasskeyMFA inside tx and
// records the use. The challenge is consumed first, outside tx.
func (s *Service) checkPasskeyAssertion(ctx context.Context, tx pgx.Tx, id *Identity, in PasskeyAssertion, phase string, ip netip.Addr) error {
	rp, err := s.relyingParty(id.Scope)
	if err != nil {
		return err
	}
	if len(in.Credential) == 0 || len(in.Credential) > maxCredentialBytes {
		return errPasskeyInvalid
	}
	sd, err := s.consumeChallenge(ctx, in.ChallengeID, purposeMFA, id.Scope, &id.UserID, &id.SessionID)
	if err != nil {
		return err
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes(in.Credential)
	if err != nil {
		s.passkeyFailed(ctx, &id.UserID, id.Email, phase, ip, err)
		return errPasskeyInvalid
	}
	user, rows, err := s.waUserOf(ctx, tx, id.UserID, rp.id)
	if err != nil {
		return err
	}
	cred, err := rp.wa.ValidateLogin(user, *sd, parsed)
	if err != nil {
		s.passkeyFailed(ctx, &id.UserID, id.Email, phase, ip, err)
		return errPasskeyInvalid
	}
	_, err = s.usePasskey(ctx, tx, rows, cred)
	return err
}

// VerifyPasskeyMFA presents a passkey as the second factor of the session
// and returns the new session token.
func (s *Service) VerifyPasskeyMFA(ctx context.Context, id *Identity, in PasskeyAssertion, ip netip.Addr) (string, error) {
	if !id.MFAEnabled {
		return "", httpx.Conflict("No second factor is enabled for this account.")
	}
	if err := s.mfaThrottle(id.UserID); err != nil {
		return "", err
	}
	var token string
	after := func() {}
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if err := s.checkPasskeyAssertion(ctx, tx, id, in, "verify", ip); err != nil {
			return err
		}
		var err error
		if token, err = s.rotateSession(ctx, tx, id.SessionID, true); err != nil {
			return err
		}
		if after, err = s.signedIn(ctx, tx, id.UserID, id.Email, ip); err != nil {
			return err
		}
		return WriteAudit(ctx, tx, AuditEntry{ActorType: ActorUser, ActorID: &id.UserID, ActorLabel: id.Email, Action: "auth.mfa_verified",
			EntityType: "user", EntityID: id.UserID.String(), IP: ip, Details: map[string]any{"method": "passkey"}})
	})
	if err != nil {
		s.markCloned(ctx, err, &id.UserID, id.Email, ip)
		var c errCloned
		if errors.As(err, &c) {
			return "", errPasskeyInvalid
		}
		return "", err
	}
	after()
	id.MFAVerified = true
	return token, nil
}
