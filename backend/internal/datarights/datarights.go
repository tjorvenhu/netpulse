// Package datarights carries out the data rights of contributors and of
// networks (docs/privacy.md):
//
//   - deleting an account after a grace period (RequestDeletion,
//     CancelDeletion, DeleteAccount), with the option to delete at once;
//   - erasing the stored measurements of one node from every ClickHouse
//     table that carries its ID (QueueNodeErasure);
//   - erasing the stored measurements about the targets of a network that
//     opted out (QueueNetworkErasure).
//
// The API records a request in PostgreSQL in the transaction that accepts
// it. The Worker, which runs with the scheduler role, does the slow part:
// it deletes accounts whose grace period has passed and clears the
// ClickHouse tables of each open erasure one table at a time. Every
// finished table is written to measurement_erasures.tables_done, so a
// restart resumes where the last process stopped, and a table cleared twice
// is cleared once more without harm.
package datarights

import (
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

// EnvGraceDays sets the grace period of an account deletion in days.
const EnvGraceDays = "NETPULSE_ACCOUNT_DELETION_GRACE_DAYS"

// Bounds and default of the grace period.
const (
	DefaultGraceDays = 14
	MinGraceDays     = 1
	MaxGraceDays     = 90
)

// ParseGrace reads EnvGraceDays. Empty gives the default. A value that is
// not a whole number of days between MinGraceDays and MaxGraceDays is an
// error: a typo must not delete accounts sooner than announced.
func ParseGrace(v string) (time.Duration, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return DefaultGraceDays * 24 * time.Hour, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < MinGraceDays || n > MaxGraceDays {
		return 0, fmt.Errorf("%s must be a whole number of days from %d to %d, got %q", EnvGraceDays, MinGraceDays, MaxGraceDays, v)
	}
	return time.Duration(n) * 24 * time.Hour, nil
}

// Who asked for an erasure (measurement_erasures.origin).
const (
	OriginOwner           = "owner"
	OriginAdmin           = "admin"
	OriginAccountDeletion = "account_deletion"
	OriginOptOut          = "opt_out"
)

// Kinds and states of an erasure.
const (
	KindNode    = "node"
	KindNetwork = "network"

	StatusPending = "pending"
	StatusRunning = "running"
	StatusDone    = "done"
	StatusFailed  = "failed"
)

// Actor is who acts, for the audit log.
type Actor struct {
	// Type is auth.ActorUser or auth.ActorSystem.
	Type  string
	ID    *uuid.UUID
	Label string
	IP    netip.Addr
}

// System is the actor of the worker.
var System = Actor{Type: auth.ActorSystem, Label: "data rights worker"}

// UserActor is a signed-in person.
func UserActor(id *auth.Identity, ip netip.Addr) Actor {
	return Actor{Type: auth.ActorUser, ID: &id.UserID, Label: id.Email, IP: ip}
}

// requester is the user recorded as requested_by of an erasure.
func (a Actor) requester() *uuid.UUID {
	if a.Type != auth.ActorUser {
		return nil
	}
	return a.ID
}

func (a Actor) entry(action, entityType, entityID string, details map[string]any) auth.AuditEntry {
	return auth.AuditEntry{ActorType: a.Type, ActorID: a.ID, ActorLabel: a.Label, Action: action,
		EntityType: entityType, EntityID: entityID, IP: a.IP, Details: details}
}

// MeasurementErasure is one request to delete stored measurements. The
// owner of a node sees it without scope, requester and error text.
type MeasurementErasure struct {
	ID   string `json:"id"`
	Kind string `json:"kind"` // node, network
	// NodeID is set for kind node.
	NodeID *string `json:"node_id"`
	// BlocklistID, ScopeKind and ScopeValue are set for kind network: the
	// entry that asked for it, as it was when the request was made.
	BlocklistID *string `json:"blocklist_id"`
	ScopeKind   string  `json:"scope_kind"`
	ScopeValue  string  `json:"scope_value"`
	// Targets is the number of targets whose rows go (kind network).
	Targets int `json:"targets"`
	// Origin: owner, admin, account_deletion, opt_out.
	Origin string `json:"origin"`
	// Status: pending, running, done, failed.
	Status string `json:"status"`
	// Tables are the ClickHouse tables the request clears, TablesDone those
	// already cleared.
	Tables     []string `json:"tables"`
	TablesDone []string `json:"tables_done"`
	// RowsDeleted counts the rows found in each table before it was
	// cleared.
	RowsDeleted int64 `json:"rows_deleted"`
	// Cutoff: rows measured after it stay. null: every row of the node.
	Cutoff      *contract.Time `json:"cutoff"`
	Attempts    int            `json:"attempts"`
	LastError   string         `json:"last_error"`
	RequestedBy *string        `json:"requested_by"`
	CreatedAt   contract.Time  `json:"created_at"`
	StartedAt   *contract.Time `json:"started_at"`
	FinishedAt  *contract.Time `json:"finished_at"`
}

// ForOwner strips what the owner of a node has no use for: the internal
// error text and who asked.
func (e MeasurementErasure) ForOwner() MeasurementErasure {
	e.LastError, e.RequestedBy = "", nil
	return e
}

// PendingDeletion is an account whose deletion is scheduled.
type PendingDeletion struct {
	UserID            string        `json:"user_id"`
	Email             string        `json:"email"`
	DisplayName       string        `json:"display_name"`
	RequestedAt       contract.Time `json:"requested_at"`
	ScheduledAt       contract.Time `json:"scheduled_at"`
	EraseMeasurements bool          `json:"erase_measurements"`
	// NodesPaused were paused for the deletion and resume on cancellation.
	NodesPaused int `json:"nodes_paused"`
	// OwnedNodes counts every node of the account, retired ones included.
	OwnedNodes int `json:"owned_nodes"`
}
