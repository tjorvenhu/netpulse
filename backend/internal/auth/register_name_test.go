package auth

import (
	"context"
	"errors"
	"net/netip"
	"testing"

	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
)

func TestRegisterRefusesReservedDisplayNames(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()
	ip := netip.MustParseAddr("198.51.100.10")
	if _, err := e.pool.Exec(ctx, `INSERT INTO reserved_handles (handle, reason) VALUES ('partner-lab', 'Partner')`); err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"аdmin", "ＳＵＰＰＯＲＴ", "Adm1n", "NetPulse Team", "s u p p o r t", "Partner Lab"} {
		err := e.s.Register(ctx, "mallory@example.org", "a good password", name, "", ip)
		var he *httpx.Error
		if !errors.As(err, &he) || he.Code != "validation" || len(he.Fields) != 1 ||
			he.Fields[0].Field != "display_name" || he.Fields[0].Code != "reserved_name" || he.Fields[0].Message == "" {
			t.Errorf("%q: %v", name, err)
		}
	}
	var n int
	if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM users WHERE email = 'mallory@example.org'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("a refused name created %d accounts (%v)", n, err)
	}
	for i, name := range []string{"", "Modesty Blaise", "Jürgen"} {
		if err := e.s.Register(ctx, []string{"a@example.org", "b@example.org", "c@example.org"}[i], "a good password", name, "", ip); err != nil {
			t.Errorf("%q: %v", name, err)
		}
	}
	// Administrators name accounts freely (CreateUser is not checked).
	if _, err := e.s.CreateUser(ctx, e.pool, CreateUserInput{Email: "ops@example.org", DisplayName: "Administrator", Password: "a good password",
		Role: RoleContributor, EmailVerified: true}); err != nil {
		t.Fatal(err)
	}
}
