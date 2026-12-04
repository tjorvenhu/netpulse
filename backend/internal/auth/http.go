package auth

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

// CookieName is the session cookie of the website, AdminCookieName the one of
// the operations center. Both have the path "/": the apps check the session
// while they render a page, with the cookies the browser sent for that page.
// Two names let both sessions exist on one host (development).
const (
	CookieName      = "np_session"
	AdminCookieName = "np_admin_session"
)

// SessionCookie returns the name of the session cookie of a scope.
func SessionCookie(scope string) string {
	if scope == ScopeAdmin {
		return AdminCookieName
	}
	return CookieName
}

// legacyCookiePath is where np_session lived before it moved to "/". A cookie
// left there would be sent before the new one on API requests.
func legacyCookiePath(scope string) string {
	if scope == ScopeAdmin {
		return "/api/admin/v1"
	}
	return "/api/v1"
}

func (s *Service) setCookie(w http.ResponseWriter, scope, token string, expires time.Time) {
	http.SetCookie(w, &http.Cookie{Name: SessionCookie(scope), Value: token, Path: "/", Expires: expires,
		HttpOnly: true, Secure: !s.opt.CookieInsecure, SameSite: http.SameSiteLaxMode})
	s.expireLegacyCookie(w, scope)
}

func (s *Service) clearCookie(w http.ResponseWriter, scope string) {
	http.SetCookie(w, &http.Cookie{Name: SessionCookie(scope), Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, Secure: !s.opt.CookieInsecure, SameSite: http.SameSiteLaxMode})
	s.expireLegacyCookie(w, scope)
}

func (s *Service) expireLegacyCookie(w http.ResponseWriter, scope string) {
	http.SetCookie(w, &http.Cookie{Name: CookieName, Value: "", Path: legacyCookiePath(scope), MaxAge: -1,
		HttpOnly: true, Secure: !s.opt.CookieInsecure, SameSite: http.SameSiteLaxMode})
}

type ctxKey int

const (
	ctxIdentity ctxKey = iota
	ctxAPIKey
)

// WithIdentity returns a context carrying id (for tests and for packages
// that authenticate on their own).
func WithIdentity(ctx context.Context, id *Identity) context.Context {
	return context.WithValue(ctx, ctxIdentity, id)
}

// IdentityFrom returns the signed-in user of the request, if any.
func IdentityFrom(ctx context.Context) (*Identity, bool) {
	id, ok := ctx.Value(ctxIdentity).(*Identity)
	return id, ok && id != nil
}

// CurrentUser returns the signed-in user of a request: ID, email, role,
// locale and the session state. ok is false for an anonymous request.
func CurrentUser(r *http.Request) (*Identity, bool) { return IdentityFrom(r.Context()) }

// APIKeyFrom returns the API key of the request, if any.
func APIKeyFrom(ctx context.Context) (*KeyIdentity, bool) {
	k, ok := ctx.Value(ctxAPIKey).(*KeyIdentity)
	return k, ok && k != nil
}

// Sessions resolves the session cookie of the given scope and stores the
// identity in the request context. A request without a valid session passes
// through anonymously: the Require* middleware decides what it may do.
func (s *Service) Sessions(scope string) httpx.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// More than one cookie of the name arrives when a cookie of the
			// former path is still in the browser: the first valid one counts.
			seen := false
			for _, c := range r.CookiesNamed(SessionCookie(scope)) {
				if c.Value == "" {
					continue
				}
				seen = true
				id, err := s.Authenticate(r.Context(), c.Value, scope)
				if err == nil {
					next.ServeHTTP(w, r.WithContext(WithIdentity(r.Context(), id)))
					return
				}
				var he *httpx.Error
				if !errors.As(err, &he) {
					httpx.WriteProblem(w, r, err)
					return
				}
			}
			if seen {
				s.clearCookie(w, scope)
			}
			next.ServeHTTP(w, r)
		})
	}
}

// APIKeys resolves "Authorization: Bearer np_..." and stores the key in the
// request context. A request without the header passes through; a request
// with a key that is not valid is refused.
func (s *Service) APIKeys() httpx.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h := r.Header.Get("Authorization")
			if len(h) < 8 || !strings.EqualFold(h[:7], "Bearer ") {
				next.ServeHTTP(w, r)
				return
			}
			k, err := s.AuthenticateAPIKey(r.Context(), strings.TrimSpace(h[7:]))
			if err != nil {
				httpx.WriteProblem(w, r, err)
				return
			}
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxAPIKey, k)))
		})
	}
}

// PublicRateKey is the keyFn for httpx.RateLimit on the public API: the
// limit of the API key if the request carries one, anonLimit per client
// address otherwise.
func PublicRateKey(anonLimit int) func(r *http.Request) (string, int) {
	return func(r *http.Request) (string, int) {
		if k, ok := APIKeyFrom(r.Context()); ok {
			return "key:" + k.ID.String(), k.RateLimitPerMin
		}
		return "ip:" + httpx.RateKey(r), anonLimit
	}
}

// check returns the error a request gets at the given auth level
// (httpx.AuthSession, AuthUser, AuthPermission), nil if it may pass.
func check(r *http.Request, level, permission string) (*Identity, error) {
	id, ok := IdentityFrom(r.Context())
	if !ok {
		return nil, errNoSession
	}
	if level == httpx.AuthSession {
		return id, nil
	}
	if err := id.MFAProblem(); err != nil {
		return nil, err
	}
	if id.MustChangePassword {
		return nil, httpx.PasswordChangeRequired()
	}
	if level == httpx.AuthPermission && !id.Can(permission) {
		return nil, httpx.Forbidden("Your role does not include the permission " + permission + ".")
	}
	return id, nil
}

func require(level, permission string) httpx.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, err := check(r, level, permission); err != nil {
				httpx.WriteProblem(w, r, err)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// RequireSession lets any valid session pass, also one that still has to
// present its second factor or change its password. Only the session
// endpoints themselves use it.
func RequireSession() httpx.Middleware { return require(httpx.AuthSession, "") }

// RequireUser lets a session pass that has presented its second factor
// (where one is enabled or required) and has no pending password change.
func RequireUser() httpx.Middleware { return require(httpx.AuthUser, "") }

// Require is RequireUser plus a permission of the role (see rbac.go). Use it
// behind Service.Sessions.
func Require(permission string) httpx.Middleware { return require(httpx.AuthPermission, permission) }

// RequireHandler is Require in the plain net/http form.
func RequireHandler(permission string, next http.Handler) http.Handler {
	return Require(permission)(next)
}

// Ready reports whether the signed-in user of a request may act: second
// factor presented where needed and no pending password change.
func Ready(r *http.Request) (*Identity, bool) {
	id, err := check(r, httpx.AuthUser, "")
	return id, err == nil
}

// MustIdentity returns the identity of a request that passed one of the
// Require* middlewares.
func MustIdentity(r *http.Request) *Identity {
	id, ok := IdentityFrom(r.Context())
	if !ok {
		panic("auth: handler used without a Require middleware")
	}
	return id
}

// RouterOptions configure the standard middleware chain of an API prefix.
type RouterOptions struct {
	Logger *slog.Logger
	Clock  func() time.Time
	// TrustedProxies are the CIDRs whose X-Forwarded-For is believed.
	TrustedProxies []netip.Prefix
	// AnyOriginRead lets foreign origins read GET responses without
	// credentials (public API). The admin API leaves it false.
	AnyOriginRead bool
	// APIKeys resolves "Authorization: Bearer np_..." (public API).
	APIKeys bool
}

// Router returns a router for prefix with the middleware every API route
// gets, outermost first: request ID, client address, panic recovery, access
// log, security headers, CORS, CSRF for mutating requests, session of the
// given scope and, if asked for, API keys. Routes then add RequireSession,
// RequireUser or Require(permission) through Router.With.
//
// A nil Service gives a router without session handling, which is enough to
// list routes for the OpenAPI document.
func (s *Service) Router(mux *http.ServeMux, prefix, scope string, o RouterOptions) *httpx.Router {
	return httpx.NewRouter(mux, prefix, s.Middleware(scope, o)...)
}

// Middleware returns the chain Router puts in front of every route, for a
// package that registers its routes on a mux of its own and is mounted as a
// whole (community).
func (s *Service) Middleware(scope string, o RouterOptions) []httpx.Middleware {
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	if o.Clock == nil {
		o.Clock = time.Now
	}
	mw := []httpx.Middleware{httpx.RequestID(), httpx.RealIP(o.TrustedProxies), httpx.Recover(o.Logger),
		httpx.AccessLog(o.Logger, o.Clock), httpx.SecurityHeaders()}
	if s != nil {
		origins := s.AllowedOrigins()
		if scope == ScopeAdmin {
			origins = httpx.Origins(s.opt.AdminURL)
		}
		mw = append(mw, httpx.CORS(httpx.CORSOptions{Origins: origins, AnyOriginRead: o.AnyOriginRead}), httpx.CSRF(origins...), s.Sessions(scope))
		if o.APIKeys {
			mw = append(mw, s.APIKeys())
		}
	}
	return mw
}

// ---------------------------------------------------------------------------
// Session endpoints, shared by the public and the admin API
// ---------------------------------------------------------------------------

// Handlers serves the session endpoints of one scope.
type Handlers struct {
	s     *Service
	scope string
}

// Handlers returns the session endpoints for a scope (ScopeWeb or ScopeAdmin).
func (s *Service) Handlers(scope string) *Handlers { return &Handlers{s: s, scope: scope} }

// Request and response bodies.
type (
	LoginRequest struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	CodeRequest struct {
		Code string `json:"code"`
	}
	RegisterRequest struct {
		Email       string `json:"email"`
		Password    string `json:"password"`
		DisplayName string `json:"display_name"`
		Locale      string `json:"locale"`
	}
	EmailRequest struct {
		Email string `json:"email"`
	}
	TokenRequest struct {
		Token string `json:"token"`
	}
	PasswordResetRequest struct {
		Token       string `json:"token"`
		NewPassword string `json:"new_password"`
	}
	PasswordChangeRequest struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	// StatusResponse acknowledges a request whose outcome is delivered by mail.
	StatusResponse struct {
		Status string `json:"status"`
	}
	MFADisableRequest struct {
		Password string `json:"password"`
		Code     string `json:"code"`
	}
	// RecoveryCodesRequest proves a factor for new recovery codes: either a
	// TOTP code, or a passkey (challenge_id and credential of an answer to
	// POST /auth/mfa/passkey/begin).
	RecoveryCodesRequest struct {
		Code        string          `json:"code"`
		ChallengeID string          `json:"challenge_id,omitempty"`
		Credential  json.RawMessage `json:"credential,omitempty"`
	}
	// RecoveryCodesResponse carries new recovery codes. They are shown once.
	RecoveryCodesResponse struct {
		RecoveryCodes []string `json:"recovery_codes"`
	}
	// MFAEnabledResponse carries the recovery codes. They are shown once.
	MFAEnabledResponse struct {
		RecoveryCodes []string             `json:"recovery_codes"`
		Session       contract.SessionInfo `json:"session"`
	}
)

func (h *Handlers) meta() contract.Meta {
	m := httpx.NewMeta(h.s.now())
	m.Demo = h.s.opt.DemoMode
	return m
}

// Mount registers the session endpoints. rt must already apply
// Service.Sessions(scope) and httpx.CSRF.
//
// Both scopes: POST /auth/login, /auth/logout, /auth/mfa/verify,
// /auth/mfa/setup, /auth/mfa/enable, /auth/password/change, GET
// /auth/sessions, DELETE /auth/sessions/{id}. Admin: GET /session. Web: GET
// /me, POST /auth/register, /auth/verify-email, /auth/password/forgot,
// /auth/password/reset.
func (h *Handlers) Mount(rt *httpx.Router) {
	var lim *httpx.Limiter
	if h.s != nil {
		lim = h.s.limiter
	}
	limited := func(name string, perMin int) *httpx.Router {
		if lim == nil {
			return rt
		}
		return rt.With(httpx.RateLimit(lim, "auth-"+h.scope+"-"+name, time.Minute, httpx.PerIP(perMin)))
	}
	session := rt.With(RequireSession())
	tag := "Session"

	limited("login", 30).Post("/auth/login", h.Login, httpx.Doc{Summary: "Sign in with email and password", Tag: tag,
		Body: LoginRequest{}, Response: contract.SessionInfo{}})
	session.Post("/auth/logout", h.Logout, httpx.Doc{Summary: "End the current session", Tag: tag, Auth: httpx.AuthSession, Status: 204})
	session.Post("/auth/mfa/verify", h.MFAVerify, httpx.Doc{Summary: "Present the second factor (TOTP or recovery code)", Tag: tag,
		Auth: httpx.AuthSession, Body: CodeRequest{}, Response: contract.SessionInfo{}})
	session.Post("/auth/mfa/setup", h.MFASetup, httpx.Doc{Summary: "Start TOTP setup, returns secret and provisioning URI", Tag: tag,
		Auth: httpx.AuthSession, Response: TOTPSetup{}})
	session.Post("/auth/mfa/enable", h.MFAEnable, httpx.Doc{Summary: "Enable TOTP after verifying a code, returns recovery codes once", Tag: tag,
		Auth: httpx.AuthSession, Body: CodeRequest{}, Response: MFAEnabledResponse{}})
	session.Post("/auth/mfa/disable", h.MFADisable, httpx.Doc{Summary: "Turn the own second factor off with password and code (not for roles that require one)", Tag: tag,
		Auth: httpx.AuthSession, Body: MFADisableRequest{}, Response: contract.SessionInfo{}})
	session.Post("/auth/mfa/recovery-codes", h.MFARecoveryCodes, httpx.Doc{Summary: "Replace the recovery codes after a TOTP code or a passkey, returns them once", Tag: tag,
		Auth: httpx.AuthSession, Body: RecoveryCodesRequest{}, Response: RecoveryCodesResponse{}})
	session.Get("/auth/mfa", h.MFAStatus, httpx.Doc{Summary: "Second factors of the own account", Tag: tag,
		Auth: httpx.AuthSession, Response: MFAStatus{}})
	session.Post("/auth/mfa/passkey/begin", h.PasskeyMFABegin, httpx.Doc{Summary: "Start a passkey check (second factor, or proof for renewing recovery codes)", Tag: tag,
		Auth: httpx.AuthSession, Response: PasskeyOptions{}})
	session.Post("/auth/mfa/passkey/verify", h.PasskeyMFAVerify, httpx.Doc{Summary: "Present a passkey as second factor of the session", Tag: tag,
		Auth: httpx.AuthSession, Body: PasskeyAssertion{}, Response: contract.SessionInfo{}})
	limited("passkey-begin", 30).Post("/auth/passkeys/login/begin", h.PasskeyLoginBegin, httpx.Doc{Summary: "Start a sign-in with a passkey", Tag: tag,
		Response: PasskeyOptions{}})
	limited("passkey-login", 30).Post("/auth/passkeys/login/finish", h.PasskeyLoginFinish, httpx.Doc{Summary: "Sign in with a passkey (counts as both factors)", Tag: tag,
		Body: PasskeyAssertion{}, Response: contract.SessionInfo{}})
	session.Get("/auth/passkeys", h.ListPasskeys, httpx.Doc{Summary: "List own passkeys", Tag: tag,
		Auth: httpx.AuthSession, Response: []Passkey{}})
	session.Post("/auth/passkeys/register/begin", h.PasskeyRegisterBegin, httpx.Doc{Summary: "Start creating a passkey after confirming the password", Tag: tag,
		Auth: httpx.AuthSession, Body: PasskeyRegisterBegin{}, Response: PasskeyOptions{}})
	session.Post("/auth/passkeys/register/finish", h.PasskeyRegisterFinish, httpx.Doc{Summary: "Store a new passkey; the first second factor returns recovery codes once", Tag: tag,
		Auth: httpx.AuthSession, Body: PasskeyRegisterFinish{}, Response: PasskeyRegistered{}, Status: http.StatusCreated})
	session.Patch("/auth/passkeys/{id}", h.RenamePasskey, httpx.Doc{Summary: "Rename an own passkey", Tag: tag,
		Auth: httpx.AuthSession, Body: PasskeyRename{}, Response: Passkey{}})
	session.Delete("/auth/passkeys/{id}", h.DeletePasskey, httpx.Doc{Summary: "Delete an own passkey after confirming the password", Tag: tag,
		Auth: httpx.AuthSession, Body: PasskeyDelete{}, Status: http.StatusNoContent})
	session.Post("/auth/password/change", h.PasswordChange, httpx.Doc{Summary: "Change the own password", Tag: tag,
		Auth: httpx.AuthSession, Body: PasswordChangeRequest{}, Response: contract.SessionInfo{}})
	session.Get("/auth/sessions", h.ListSessions, httpx.Doc{Summary: "List own active sessions", Tag: tag,
		Auth: httpx.AuthSession, Response: []SessionView{}})
	session.Delete("/auth/sessions/{id}", h.RevokeSession, httpx.Doc{Summary: "Revoke one own session", Tag: tag,
		Auth: httpx.AuthSession, Status: 204})

	if h.scope == ScopeAdmin {
		session.Get("/session", h.Session, httpx.Doc{Summary: "Current session", Tag: tag, Auth: httpx.AuthSession, Response: contract.SessionInfo{}})
		return
	}
	session.Get("/me", h.Session, httpx.Doc{Summary: "Current session", Tag: tag, Auth: httpx.AuthSession, Response: contract.SessionInfo{}})
	limited("register", 5).Post("/auth/register", h.Register, httpx.Doc{Summary: "Register a contributor account (when enabled)", Tag: tag,
		Body: RegisterRequest{}, Response: StatusResponse{}, Status: 202})
	limited("verify", 10).Post("/auth/verify-email", h.VerifyEmail, httpx.Doc{Summary: "Confirm the email address with the mailed token", Tag: tag,
		Body: TokenRequest{}, Status: 204})
	limited("forgot", 5).Post("/auth/password/forgot", h.PasswordForgot, httpx.Doc{Summary: "Request a password reset mail", Tag: tag,
		Body: EmailRequest{}, Response: StatusResponse{}, Status: 202})
	limited("reset", 10).Post("/auth/password/reset", h.PasswordReset, httpx.Doc{Summary: "Set a new password with the mailed token", Tag: tag,
		Body: PasswordResetRequest{}, Status: 204})
}

// Login handles POST /auth/login.
func (h *Handlers) Login(w http.ResponseWriter, r *http.Request) error {
	var in LoginRequest
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if in.Email == "" || in.Password == "" {
		return httpx.Validation("Email and password are required.")
	}
	res, err := h.s.Login(r.Context(), LoginInput{Email: in.Email, Password: in.Password, Scope: h.scope,
		IP: httpx.ClientIP(r), UserAgent: r.UserAgent(), RateKey: httpx.RateKey(r)})
	if err != nil {
		return err
	}
	h.s.setCookie(w, h.scope, res.Token, res.Identity.AbsoluteExpiresAt)
	return httpx.OK(w, res.Identity.Info(), h.meta())
}

// Logout handles POST /auth/logout.
func (h *Handlers) Logout(w http.ResponseWriter, r *http.Request) error {
	if err := h.s.Logout(r.Context(), MustIdentity(r), httpx.ClientIP(r)); err != nil {
		return err
	}
	h.s.clearCookie(w, h.scope)
	return httpx.NoContent(w)
}

// Session handles GET /session and GET /me.
func (h *Handlers) Session(w http.ResponseWriter, r *http.Request) error {
	return httpx.OK(w, MustIdentity(r).Info(), h.meta())
}

// MFAVerify handles POST /auth/mfa/verify.
func (h *Handlers) MFAVerify(w http.ResponseWriter, r *http.Request) error {
	var in CodeRequest
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	id := MustIdentity(r)
	token, err := h.s.VerifyMFA(r.Context(), id, in.Code, httpx.ClientIP(r))
	if err != nil {
		return err
	}
	h.s.setCookie(w, h.scope, token, id.AbsoluteExpiresAt)
	return httpx.OK(w, id.Info(), h.meta())
}

// MFASetup handles POST /auth/mfa/setup.
func (h *Handlers) MFASetup(w http.ResponseWriter, r *http.Request) error {
	id := MustIdentity(r)
	// With a factor enabled, the session must have presented it. Without
	// one, setup is exactly what an unverified session is allowed to do.
	if id.MFAEnabled && !id.MFAVerified {
		return id.MFAProblem()
	}
	setup, err := h.s.SetupTOTP(r.Context(), id, httpx.ClientIP(r))
	if err != nil {
		return err
	}
	return httpx.OK(w, setup, h.meta())
}

// MFAEnable handles POST /auth/mfa/enable.
func (h *Handlers) MFAEnable(w http.ResponseWriter, r *http.Request) error {
	var in CodeRequest
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	id := MustIdentity(r)
	codes, token, err := h.s.EnableTOTP(r.Context(), id, in.Code, httpx.ClientIP(r))
	if err != nil {
		return err
	}
	h.s.setCookie(w, h.scope, token, id.AbsoluteExpiresAt)
	return httpx.OK(w, MFAEnabledResponse{RecoveryCodes: codes, Session: id.Info()}, h.meta())
}

// MFADisable handles POST /auth/mfa/disable.
func (h *Handlers) MFADisable(w http.ResponseWriter, r *http.Request) error {
	var in MFADisableRequest
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	id := MustIdentity(r)
	if err := id.MFAProblem(); err != nil {
		return err
	}
	token, err := h.s.DisableTOTP(r.Context(), id, in.Password, in.Code, httpx.ClientIP(r))
	if err != nil {
		return err
	}
	h.s.setCookie(w, h.scope, token, id.AbsoluteExpiresAt)
	return httpx.OK(w, id.Info(), h.meta())
}

// MFARecoveryCodes handles POST /auth/mfa/recovery-codes.
func (h *Handlers) MFARecoveryCodes(w http.ResponseWriter, r *http.Request) error {
	var in RecoveryCodesRequest
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	id := MustIdentity(r)
	if err := id.MFAProblem(); err != nil {
		return err
	}
	var passkey *PasskeyAssertion
	if in.ChallengeID != "" || len(in.Credential) > 0 {
		passkey = &PasskeyAssertion{ChallengeID: in.ChallengeID, Credential: in.Credential}
	}
	codes, err := h.s.RegenerateRecoveryCodes(r.Context(), id, in.Code, passkey, httpx.ClientIP(r))
	if err != nil {
		return err
	}
	return httpx.OK(w, RecoveryCodesResponse{RecoveryCodes: codes}, h.meta())
}

// MFAStatus handles GET /auth/mfa.
func (h *Handlers) MFAStatus(w http.ResponseWriter, r *http.Request) error {
	st, err := h.s.MFAStatus(r.Context(), MustIdentity(r))
	if err != nil {
		return err
	}
	return httpx.OK(w, st, h.meta())
}

// PasskeyMFABegin handles POST /auth/mfa/passkey/begin.
func (h *Handlers) PasskeyMFABegin(w http.ResponseWriter, r *http.Request) error {
	opts, err := h.s.BeginPasskeyMFA(r.Context(), MustIdentity(r))
	if err != nil {
		return err
	}
	return httpx.OK(w, opts, h.meta())
}

// PasskeyMFAVerify handles POST /auth/mfa/passkey/verify.
func (h *Handlers) PasskeyMFAVerify(w http.ResponseWriter, r *http.Request) error {
	var in PasskeyAssertion
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	id := MustIdentity(r)
	token, err := h.s.VerifyPasskeyMFA(r.Context(), id, in, httpx.ClientIP(r))
	if err != nil {
		return err
	}
	h.s.setCookie(w, h.scope, token, id.AbsoluteExpiresAt)
	return httpx.OK(w, id.Info(), h.meta())
}

// PasskeyLoginBegin handles POST /auth/passkeys/login/begin.
func (h *Handlers) PasskeyLoginBegin(w http.ResponseWriter, r *http.Request) error {
	opts, err := h.s.BeginPasskeyLogin(r.Context(), h.scope, httpx.RateKey(r))
	if err != nil {
		return err
	}
	return httpx.OK(w, opts, h.meta())
}

// PasskeyLoginFinish handles POST /auth/passkeys/login/finish.
func (h *Handlers) PasskeyLoginFinish(w http.ResponseWriter, r *http.Request) error {
	var in PasskeyAssertion
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	res, err := h.s.FinishPasskeyLogin(r.Context(), PasskeyLoginInput{Assertion: in, Scope: h.scope,
		IP: httpx.ClientIP(r), UserAgent: r.UserAgent(), RateKey: httpx.RateKey(r)})
	if err != nil {
		return err
	}
	h.s.setCookie(w, h.scope, res.Token, res.Identity.AbsoluteExpiresAt)
	return httpx.OK(w, res.Identity.Info(), h.meta())
}

// ListPasskeys handles GET /auth/passkeys.
func (h *Handlers) ListPasskeys(w http.ResponseWriter, r *http.Request) error {
	id := MustIdentity(r)
	if err := sessionMayManage(id); err != nil {
		return err
	}
	list, err := h.s.ListPasskeys(r.Context(), id)
	if err != nil {
		return err
	}
	return httpx.OK(w, list, h.meta())
}

// PasskeyRegisterBegin handles POST /auth/passkeys/register/begin.
func (h *Handlers) PasskeyRegisterBegin(w http.ResponseWriter, r *http.Request) error {
	var in PasskeyRegisterBegin
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	opts, err := h.s.BeginPasskeyRegistration(r.Context(), MustIdentity(r), in.Password, httpx.ClientIP(r))
	if err != nil {
		return err
	}
	return httpx.OK(w, opts, h.meta())
}

// PasskeyRegisterFinish handles POST /auth/passkeys/register/finish.
func (h *Handlers) PasskeyRegisterFinish(w http.ResponseWriter, r *http.Request) error {
	var in PasskeyRegisterFinish
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	id := MustIdentity(r)
	out, token, err := h.s.FinishPasskeyRegistration(r.Context(), id, in, httpx.ClientIP(r))
	if err != nil {
		return err
	}
	if token != "" {
		h.s.setCookie(w, h.scope, token, id.AbsoluteExpiresAt)
	}
	return httpx.Created(w, out, h.meta())
}

// RenamePasskey handles PATCH /auth/passkeys/{id}.
func (h *Handlers) RenamePasskey(w http.ResponseWriter, r *http.Request) error {
	pid, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		return httpx.NotFound("Passkey")
	}
	var in PasskeyRename
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	id := MustIdentity(r)
	if err := sessionMayManage(id); err != nil {
		return err
	}
	p, err := h.s.RenamePasskey(r.Context(), id, pid, in.Name, httpx.ClientIP(r))
	if err != nil {
		return err
	}
	return httpx.OK(w, p, h.meta())
}

// DeletePasskey handles DELETE /auth/passkeys/{id}.
func (h *Handlers) DeletePasskey(w http.ResponseWriter, r *http.Request) error {
	pid, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		return httpx.NotFound("Passkey")
	}
	var in PasskeyDelete
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	id := MustIdentity(r)
	if err := sessionMayManage(id); err != nil {
		return err
	}
	token, err := h.s.DeletePasskey(r.Context(), id, pid, in.Password, httpx.ClientIP(r))
	if err != nil {
		return err
	}
	if token != "" {
		h.s.setCookie(w, h.scope, token, id.AbsoluteExpiresAt)
	}
	return httpx.NoContent(w)
}

// PasswordChange handles POST /auth/password/change.
func (h *Handlers) PasswordChange(w http.ResponseWriter, r *http.Request) error {
	var in PasswordChangeRequest
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	id := MustIdentity(r)
	if id.MFAEnabled && !id.MFAVerified {
		return id.MFAProblem()
	}
	token, err := h.s.ChangePassword(r.Context(), id, in.CurrentPassword, in.NewPassword, httpx.ClientIP(r))
	if err != nil {
		return err
	}
	h.s.setCookie(w, h.scope, token, id.AbsoluteExpiresAt)
	return httpx.OK(w, id.Info(), h.meta())
}

// ListSessions handles GET /auth/sessions.
func (h *Handlers) ListSessions(w http.ResponseWriter, r *http.Request) error {
	list, err := h.s.ListSessions(r.Context(), MustIdentity(r))
	if err != nil {
		return err
	}
	return httpx.OK(w, list, h.meta())
}

// RevokeSession handles DELETE /auth/sessions/{id}.
func (h *Handlers) RevokeSession(w http.ResponseWriter, r *http.Request) error {
	sid, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		return httpx.NotFound("Session")
	}
	id := MustIdentity(r)
	if err := h.s.RevokeSession(r.Context(), id, sid); err != nil {
		return err
	}
	if sid == id.SessionID {
		h.s.clearCookie(w, h.scope)
	}
	return httpx.NoContent(w)
}

// Register handles POST /auth/register.
func (h *Handlers) Register(w http.ResponseWriter, r *http.Request) error {
	var in RegisterRequest
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if err := h.s.Register(r.Context(), in.Email, in.Password, in.DisplayName, in.Locale, httpx.ClientIP(r)); err != nil {
		return err
	}
	return httpx.Data(w, http.StatusAccepted, StatusResponse{Status: "verification_sent"}, h.meta(), nil)
}

// VerifyEmail handles POST /auth/verify-email.
func (h *Handlers) VerifyEmail(w http.ResponseWriter, r *http.Request) error {
	var in TokenRequest
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if err := h.s.VerifyEmail(r.Context(), in.Token, httpx.ClientIP(r)); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

// PasswordForgot handles POST /auth/password/forgot.
func (h *Handlers) PasswordForgot(w http.ResponseWriter, r *http.Request) error {
	var in EmailRequest
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if err := h.s.ForgotPassword(r.Context(), in.Email, h.scope, httpx.ClientIP(r)); err != nil {
		return err
	}
	return httpx.Data(w, http.StatusAccepted, StatusResponse{Status: "sent_if_registered"}, h.meta(), nil)
}

// PasswordReset handles POST /auth/password/reset.
func (h *Handlers) PasswordReset(w http.ResponseWriter, r *http.Request) error {
	var in PasswordResetRequest
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if err := h.s.ResetPassword(r.Context(), in.Token, in.NewPassword, httpx.ClientIP(r)); err != nil {
		return err
	}
	return httpx.NoContent(w)
}
