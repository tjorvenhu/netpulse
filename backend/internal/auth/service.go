// Package auth implements accounts, sessions, passwords, TOTP, API keys, the
// role and permission model and the audit log writer of the controller.
//
// Security properties, in short:
//   - Passwords: argon2id, parameters in the hash, constant-time comparison,
//     a dummy verification for unknown accounts so timing does not reveal
//     which addresses exist.
//   - Sessions and all tokens: 256 bit random values, only SHA-256 is stored.
//   - Second factor: TOTP with replay protection, passkeys (passkeys.go) and
//     hashed recovery codes.
//     The TOTP secret is stored encrypted (AES-256-GCM, key derived from the
//     server secret key, bound to the user ID).
//   - Every security-relevant event is written to audit_logs without secrets.
package auth

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
)

// Session scopes.
const (
	ScopeWeb   = "web"
	ScopeAdmin = "admin"
)

// Options are the configuration values auth needs. The server bootstrap
// fills them from NETPULSE_* variables.
type Options struct {
	// PublicURL and AdminURL are the site URLs. They are the allowed origins
	// of mutating requests and the base of links in mails.
	PublicURL string
	AdminURL  string
	BrandName string
	// SecretKey is NETPULSE_SECRET_KEY decoded: exactly 32 bytes.
	SecretKey []byte
	// PreviousSecretKeys are NETPULSE_SECRET_KEY_PREVIOUS decoded. They open
	// TOTP secrets and check recovery codes, they never seal.
	PreviousSecretKeys [][]byte
	// PublicRegistration allows POST /auth/register.
	PublicRegistration bool
	// BootstrapEmail is the address of the first super administrator, created
	// when the users table is empty (see EnsureBootstrapAdmin).
	BootstrapEmail string
	// DemoMode sets meta.demo on the responses of the auth endpoints.
	DemoMode bool
	// CookieInsecure drops the Secure attribute of the session cookie. Only
	// for local development over plain HTTP.
	CookieInsecure bool

	// Paths of the pages that take the token of a mail link, relative to the
	// site URL. Defaults: /account/verify-email and /account/reset-password.
	VerifyEmailPath   string
	ResetPasswordPath string

	// Session lifetimes. Defaults: web 14 d idle and 30 d absolute, admin
	// 1 h idle and 12 h absolute.
	WebSessionIdle   time.Duration
	WebSessionMax    time.Duration
	AdminSessionIdle time.Duration
	AdminSessionMax  time.Duration

	// MaxFailedLogins failed passwords in a row lock the account for
	// LockoutDuration. Defaults: 8 and 15 minutes.
	MaxFailedLogins int
	LockoutDuration time.Duration
	// LoginPerIPPerMin bounds login attempts per client address. Default 10.
	LoginPerIPPerMin int

	// Argon2 overrides the password hashing cost. Zero value: DefaultArgon2.
	Argon2 Argon2Params
}

func (o *Options) defaults() {
	def := func(d *time.Duration, v time.Duration) {
		if *d <= 0 {
			*d = v
		}
	}
	def(&o.WebSessionIdle, 14*24*time.Hour)
	def(&o.WebSessionMax, 30*24*time.Hour)
	def(&o.AdminSessionIdle, time.Hour)
	def(&o.AdminSessionMax, 12*time.Hour)
	def(&o.LockoutDuration, 15*time.Minute)
	if o.MaxFailedLogins <= 0 {
		o.MaxFailedLogins = 8
	}
	if o.LoginPerIPPerMin <= 0 {
		o.LoginPerIPPerMin = 10
	}
	if o.Argon2.MemoryKiB == 0 {
		o.Argon2 = DefaultArgon2
	}
	if o.BrandName == "" {
		o.BrandName = "NetPulse"
	}
	if o.VerifyEmailPath == "" {
		o.VerifyEmailPath = "/account/verify-email"
	}
	if o.ResetPasswordPath == "" {
		o.ResetPasswordPath = "/account/reset-password"
	}
}

// Deps are the dependencies of the auth service.
type Deps struct {
	Pool   *pgxpool.Pool
	Logger *slog.Logger
	Clock  func() time.Time
	// Mailer sends verification and reset mails. nil: LogMailer.
	Mailer Mailer
	// Limiter is shared with the HTTP layer. nil: a private one.
	Limiter *httpx.Limiter
	Options Options
	// OnSignIn runs in the transaction of every completed sign-in. Account
	// deletion uses it: signing in cancels a requested deletion. Optional.
	OnSignIn SignInHook
}

// Service is the auth service. Create it with New.
type Service struct {
	pool    *pgxpool.Pool
	log     *slog.Logger
	now     func() time.Time
	mailer  Mailer
	limiter *httpx.Limiter
	opt     Options

	totpBox *Box
	// macKeys check recovery codes. [0] belongs to the current secret.
	macKeys   [][]byte
	rps       map[string]*relyingParty
	dummyHash string
	mailWG    sync.WaitGroup
	onSignIn  SignInHook
}

// New validates the options and returns the service.
func New(d Deps) (*Service, error) {
	d.Options.defaults()
	if d.Logger == nil {
		d.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if d.Clock == nil {
		d.Clock = time.Now
	}
	if d.Limiter == nil {
		d.Limiter = httpx.NewLimiter(d.Clock)
	}
	if d.Mailer == nil {
		d.Mailer = LogMailer{Logger: d.Logger}
	}
	box, err := NewBox(d.Options.SecretKey, "totp", d.Options.PreviousSecretKeys...)
	if err != nil {
		return nil, err
	}
	// The dummy hash has the current cost, so verifying against it takes as
	// long as verifying a real password.
	dummy, err := HashPassword(NewToken(), d.Options.Argon2)
	if err != nil {
		return nil, err
	}
	return &Service{
		pool: d.Pool, log: d.Logger, now: d.Clock, mailer: d.Mailer, limiter: d.Limiter, opt: d.Options,
		totpBox: box, macKeys: recoveryMACKeys(d.Options.SecretKey, d.Options.PreviousSecretKeys), dummyHash: dummy,
		rps: newRelyingParties(d.Options), onSignIn: d.OnSignIn,
	}, nil
}

func recoveryMACKeys(current []byte, previous [][]byte) [][]byte {
	out := [][]byte{deriveKey(current, "mac/recovery")}
	for _, k := range previous {
		if !bytes.Equal(k, current) {
			out = append(out, deriveKey(k, "mac/recovery"))
		}
	}
	return out
}

// Options returns the effective options (defaults applied).
func (s *Service) Options() Options { return s.opt }

// Limiter returns the rate limiter the service uses.
func (s *Service) Limiter() *httpx.Limiter { return s.limiter }

// AllowedOrigins returns the origins accepted for mutating requests.
func (s *Service) AllowedOrigins() []string { return httpx.Origins(s.opt.PublicURL, s.opt.AdminURL) }

// Querier is the part of pgxpool.Pool and pgx.Tx the service needs, so that
// callers can run auth writes inside their own transaction.
type Querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// inTx runs fn in a transaction.
func (s *Service) inTx(ctx context.Context, fn func(tx pgx.Tx) error) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("auth: begin: %w", err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck
	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("auth: commit: %w", err)
	}
	return nil
}

func ipArg(a netip.Addr) any {
	if !a.IsValid() {
		return nil
	}
	return a
}

// NormalizeEmail trims and lower-cases an address and checks its basic shape.
// Deliverability is proven by the verification mail, not by a pattern.
func NormalizeEmail(email string) (string, error) {
	e := strings.ToLower(strings.TrimSpace(email))
	at := strings.LastIndexByte(e, '@')
	if len(e) > 254 || at < 1 || at == len(e)-1 || strings.ContainsAny(e, " \t\r\n<>,;\"") || !strings.Contains(e[at+1:], ".") {
		return "", httpx.Validation("The email address is not valid.", httpx.Field("email", "must be an email address"))
	}
	return e, nil
}

// User is an account as the service sees it.
type User struct {
	ID                 uuid.UUID
	Email              string
	DisplayName        string
	Role               Role
	Status             string
	Locale             string
	EmailVerified      bool
	MFAEnabled         bool
	MustChangePassword bool
	CreatedAt          time.Time
	LastLoginAt        *time.Time
}

const userColumns = `u.id, u.email::text, u.display_name, u.role, u.status, u.locale, u.email_verified_at IS NOT NULL,
	` + MFAEnabledSQL + `, u.must_change_password, u.created_at, u.last_login_at`

func scanUser(row pgx.Row) (User, error) {
	var u User
	err := row.Scan(&u.ID, &u.Email, &u.DisplayName, &u.Role, &u.Status, &u.Locale, &u.EmailVerified,
		&u.MFAEnabled, &u.MustChangePassword, &u.CreatedAt, &u.LastLoginAt)
	return u, err
}

// UserByID loads an account that is not deleted.
func (s *Service) UserByID(ctx context.Context, q Querier, id uuid.UUID) (User, error) {
	u, err := scanUser(q.QueryRow(ctx, `SELECT `+userColumns+` FROM users u WHERE u.id = $1 AND u.deleted_at IS NULL`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return u, httpx.NotFound("User")
	}
	if err != nil {
		return u, fmt.Errorf("auth: load user: %w", err)
	}
	return u, nil
}
