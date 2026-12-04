package auth

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// bootstrapLockKey serializes the first-administrator check between server
// processes that start at the same time.
const bootstrapLockKey = 0x4e505f424f4f54 // "NP_BOOT"

// EnsureBootstrapAdmin creates the first super administrator when the users
// table is empty. The account gets a random one-time password that is written
// to the log exactly once, must change it at the first login, and (like every
// administrator) must set up a second factor before the admin API opens.
//
// It returns created = false when users exist already or no BootstrapEmail is
// configured. Call it once at startup, after the migrations.
func (s *Service) EnsureBootstrapAdmin(ctx context.Context) (created bool, err error) {
	if s.opt.BootstrapEmail == "" {
		return false, nil
	}
	email, err := NormalizeEmail(s.opt.BootstrapEmail)
	if err != nil {
		return false, fmt.Errorf("auth: bootstrap email: %w", err)
	}
	password := randomBase32(15) // 120 bits, 24 characters
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, int64(bootstrapLockKey)); err != nil {
			return fmt.Errorf("auth: bootstrap lock: %w", err)
		}
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&n); err != nil {
			return fmt.Errorf("auth: count users: %w", err)
		}
		if n > 0 {
			return nil
		}
		id, err := s.CreateUser(ctx, tx, CreateUserInput{Email: email, DisplayName: "Administrator", Password: password,
			Role: RoleSuperAdmin, EmailVerified: true, MustChangePassword: true})
		if err != nil {
			return err
		}
		created = true
		return WriteAudit(ctx, tx, AuditEntry{ActorType: ActorSystem, Action: "user.bootstrap", EntityType: "user", EntityID: id.String(),
			Details: map[string]any{"email": email, "role": string(RoleSuperAdmin)}})
	})
	if err != nil || !created {
		return false, err
	}
	s.log.Warn("first administrator created: sign in to the operations center, set a new password and a second factor. This password is shown only once.",
		"email", email, "one_time_password", password)
	return true, nil
}
