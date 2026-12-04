package registry

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/registry/netpolicy"
)

// The review workflow:
//
//	pending_review --Approve--> approved --Disable--> disabled
//	pending_review --Reject---> rejected              disabled --Enable--> approved
//	rejected       --Reopen---> pending_review
//	any status     --OptOut---> opted_out --Reopen (administrator)--> pending_review
//
// Only an approved, enabled target is measured. Every transition writes a
// review row and, when the target stops being measurable, removes its
// assignments in the same transaction.

// transition applies fn to the locked target and stores status, enabled
// flag, basis and note.
func (s *Service) transition(ctx context.Context, id string, actor Actor, action, note string, fn func(tx pgx.Tx, t *Target) error) (Target, error) {
	var out Target
	notify := false
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		cur, err := lockTarget(ctx, tx, id)
		if err != nil {
			return err
		}
		if cur.MergedInto != "" {
			return fmt.Errorf("%w: the target was merged into %s", ErrTransition, cur.MergedInto)
		}
		next := cur
		if err := fn(tx, &next); err != nil {
			return err
		}
		now := s.now()
		changes := map[string]change{}
		if next.Status != cur.Status {
			changes["status"] = change{From: cur.Status, To: next.Status}
		}
		if next.Enabled != cur.Enabled {
			changes["enabled"] = change{From: cur.Enabled, To: next.Enabled}
		}
		if next.ApprovalBasis != cur.ApprovalBasis {
			changes["approval_basis"] = change{From: cur.ApprovalBasis, To: next.ApprovalBasis}
		}
		if next.ApprovalNote != cur.ApprovalNote {
			changes["approval_note"] = change{From: cur.ApprovalNote, To: next.ApprovalNote}
		}
		if _, err := tx.Exec(ctx, `
UPDATE targets SET status = $2, enabled = $3, approval_basis = $4, approval_note = $5, updated_at = $6 WHERE id = $1::uuid`,
			id, next.Status, next.Enabled, next.ApprovalBasis, next.ApprovalNote, now); err != nil {
			return pgErr(err, "update target status")
		}
		if err := addReview(ctx, tx, now, id, actor, action, note, changes); err != nil {
			return err
		}
		if cur.Measurable() && !next.Measurable() {
			if _, err := stopAndBump(ctx, tx, now, []string{id}); err != nil {
				return err
			}
		}
		notify = cur.Measurable() != next.Measurable()
		out, err = getTarget(ctx, tx, id)
		return err
	})
	if err != nil {
		return Target{}, err
	}
	if notify {
		s.changed(ChangeTarget)
	}
	return out, nil
}

func wrongStatus(t *Target, want string) error {
	return fmt.Errorf("%w: the target is %s, this needs %s", ErrTransition, t.Status, want)
}

// checkMeasurableNow re-checks what a target must satisfy at the moment it
// becomes measurable: the stored fields still pass validation and the
// blocklist does not cover it.
func (s *Service) checkMeasurableNow(ctx context.Context, tx pgx.Tx, t *Target) error {
	in := t.TargetInput
	NormalizeTarget(&in)
	errs := append(CheckTarget(&in), checkApprovable(&in)...)
	if len(errs) > 0 {
		return &ValidationError{Fields: errs}
	}
	if t.ValidationStatus == "failing" {
		return invalid("validation_status", "failing", "the target fails validation: %s", t.ValidationDetail)
	}
	return checkBlocked(ctx, tx, s.now(), t.Host, t.ASN)
}

// Approve moves a pending target to approved. basis and note replace the
// stored approval basis and note when they are not empty. The target must
// have a documented basis afterwards (community_submitted is not one).
func (s *Service) Approve(ctx context.Context, id string, actor Actor, basis, note string) (Target, error) {
	return s.transition(ctx, id, actor, ActionApproved, note, func(tx pgx.Tx, t *Target) error {
		if t.Status != StatusPendingReview {
			return wrongStatus(t, StatusPendingReview)
		}
		if basis != "" {
			t.ApprovalBasis = strings.TrimSpace(basis)
		}
		if strings.TrimSpace(note) != "" {
			t.ApprovalNote = strings.TrimSpace(note)
		}
		t.Status, t.Enabled = StatusApproved, true
		return s.checkMeasurableNow(ctx, tx, t)
	})
}

// Reject moves a pending target to rejected.
func (s *Service) Reject(ctx context.Context, id string, actor Actor, note string) (Target, error) {
	return s.transition(ctx, id, actor, ActionRejected, note, func(_ pgx.Tx, t *Target) error {
		if t.Status != StatusPendingReview {
			return wrongStatus(t, StatusPendingReview)
		}
		t.Status = StatusRejected
		return nil
	})
}

// Disable takes an approved target out of measurement. Its assignments are
// removed before the call returns.
func (s *Service) Disable(ctx context.Context, id string, actor Actor, note string) (Target, error) {
	return s.transition(ctx, id, actor, ActionDisabled, note, func(_ pgx.Tx, t *Target) error {
		if t.Status != StatusApproved {
			return wrongStatus(t, StatusApproved)
		}
		t.Status, t.Enabled = StatusDisabled, false
		return nil
	})
}

// Enable puts a disabled target back into measurement. It fails while the
// blocklist covers the target.
func (s *Service) Enable(ctx context.Context, id string, actor Actor, note string) (Target, error) {
	return s.transition(ctx, id, actor, ActionEnabled, note, func(tx pgx.Tx, t *Target) error {
		if t.Status != StatusDisabled {
			return wrongStatus(t, StatusDisabled)
		}
		t.Status, t.Enabled = StatusApproved, true
		return s.checkMeasurableNow(ctx, tx, t)
	})
}

// OptOut records that the operator of the endpoint does not want it
// measured. The status is final: only an administrator can reopen it.
func (s *Service) OptOut(ctx context.Context, id string, actor Actor, in OptOutInput) (Target, error) {
	var blocked BlockResult
	out, err := s.transition(ctx, id, actor, ActionOptedOut, in.Note, func(tx pgx.Tx, t *Target) error {
		if t.Status == StatusOptedOut {
			return wrongStatus(t, "any other status")
		}
		t.Status, t.Enabled = StatusOptedOut, false
		if !in.Block {
			return nil
		}
		kind, value := netpolicy.KindHostname, t.Host
		if _, err := netip.ParseAddr(t.Host); err == nil {
			kind = netpolicy.KindCIDR
		}
		var err error
		blocked, err = s.addBlocklistEntry(ctx, tx, BlocklistInput{Kind: kind, Value: value, Reason: in.Note, RequestedBy: in.RequestedBy, Origin: "opt_out"}, actor, id)
		return err
	})
	if err == nil && in.Block && blocked.PlanVersionsBumped > 0 {
		s.changed(ChangeTarget)
	}
	return out, err
}

// Reopen sends a rejected or opted-out target back to review. Reversing an
// opt-out needs an administrator.
func (s *Service) Reopen(ctx context.Context, id string, actor Actor, note string) (Target, error) {
	return s.transition(ctx, id, actor, ActionSubmitted, note, func(_ pgx.Tx, t *Target) error {
		switch t.Status {
		case StatusRejected:
		case StatusOptedOut:
			if !actor.Admin {
				return fmt.Errorf("%w: only an administrator can reverse an opt-out", ErrForbidden)
			}
		default:
			return wrongStatus(t, "rejected or opted_out")
		}
		t.Status, t.Enabled = StatusPendingReview, true
		return nil
	})
}

// MergeTargets marks one target as a duplicate of another. The duplicate
// keeps its row (results point at its ID) but leaves every list and is never
// measured again. The surviving target is not changed.
func (s *Service) MergeTargets(ctx context.Context, duplicateID, intoID string, actor Actor, note string) (Target, error) {
	if duplicateID == intoID {
		return Target{}, invalid("into", "same_target", "a target cannot be merged into itself")
	}
	if !validID(duplicateID) || !validID(intoID) {
		return Target{}, ErrNotFound
	}
	var out Target
	notify := false
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		// Lock in a fixed order so two opposite merges cannot deadlock.
		first, second := duplicateID, intoID
		if second < first {
			first, second = second, first
		}
		if _, err := lockTarget(ctx, tx, first); err != nil {
			return err
		}
		if _, err := lockTarget(ctx, tx, second); err != nil {
			return err
		}
		dup, err := getTarget(ctx, tx, duplicateID)
		if err != nil {
			return err
		}
		into, err := getTarget(ctx, tx, intoID)
		if err != nil {
			return err
		}
		if dup.MergedInto != "" {
			return fmt.Errorf("%w: the duplicate was already merged into %s", ErrTransition, dup.MergedInto)
		}
		if into.MergedInto != "" {
			return fmt.Errorf("%w: the surviving target was itself merged into %s", ErrTransition, into.MergedInto)
		}
		now := s.now()
		status := dup.Status
		if status == StatusApproved {
			status = StatusDisabled
		}
		if _, err := tx.Exec(ctx, `
UPDATE targets SET merged_into = $2::uuid, enabled = false, status = $3, updated_at = $4 WHERE id = $1::uuid`, duplicateID, intoID, status, now); err != nil {
			return pgErr(err, "merge target")
		}
		// Rows that were merged into the duplicate earlier follow it.
		if _, err := tx.Exec(ctx, `UPDATE targets SET merged_into = $2::uuid, updated_at = $3 WHERE merged_into = $1::uuid`, duplicateID, intoID, now); err != nil {
			return pgErr(err, "merge target")
		}
		changes := map[string]change{"merged_into": {To: intoID}}
		if status != dup.Status {
			changes["status"] = change{From: dup.Status, To: status}
		}
		if dup.Enabled {
			changes["enabled"] = change{From: true, To: false}
		}
		if err := addReview(ctx, tx, now, duplicateID, actor, ActionMerged, note, changes); err != nil {
			return err
		}
		if err := addReview(ctx, tx, now, intoID, actor, ActionMerged, note, map[string]change{"absorbed": {To: map[string]string{"id": dup.ID, "slug": dup.Slug, "host": dup.Host}}}); err != nil {
			return err
		}
		if _, err := stopAndBump(ctx, tx, now, []string{duplicateID}); err != nil {
			return err
		}
		notify = dup.Measurable()
		out, err = getTarget(ctx, tx, intoID)
		return err
	})
	if err != nil {
		return Target{}, err
	}
	if notify {
		s.changed(ChangeTarget)
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// Validation
// ---------------------------------------------------------------------------

// resolveTimeout bounds one lookup of Revalidate.
const resolveTimeout = 5 * time.Second

// validate computes the validation state of a target.
//
// "failing" is reserved for facts that make measuring wrong: the stored
// fields break a rule, the blocklist covers the target, or the name
// resolves to an address that is not public. A name that does not resolve at
// the moment gives "unknown": an outage of the target's DNS is something to
// measure, not a reason to stop measuring.
func (s *Service) validate(ctx context.Context, t *Target, list *netpolicy.Blocklist) (status, detail string) {
	in := t.TargetInput
	NormalizeTarget(&in)
	if errs := CheckTarget(&in); len(errs) > 0 {
		return "failing", errs[0].Field + ": " + errs[0].Message
	}
	if e, hit := list.Match(t.Host, asnOf(t.ASN)); hit {
		return "failing", fmt.Sprintf("Covered by the blocklist entry %s %s.", e.Kind, e.Value)
	}
	if _, err := netip.ParseAddr(t.Host); err == nil || s.resolver == nil {
		return "ok", ""
	}
	var addrs []netip.Addr
	var notes []string
	for _, family := range []struct {
		version int
		network string
	}{{4, "ip4"}, {6, "ip6"}} {
		if t.IPVersion != 0 && t.IPVersion != family.version {
			continue
		}
		lookupCtx, cancel := context.WithTimeout(ctx, resolveTimeout)
		found, err := s.resolver.LookupNetIP(lookupCtx, family.network, t.Host)
		cancel()
		if err != nil {
			var dnsErr *net.DNSError
			// A missing record of one family is normal when both are asked for.
			if errors.As(err, &dnsErr) && dnsErr.IsNotFound && t.IPVersion == 0 {
				continue
			}
			notes = append(notes, fmt.Sprintf("IPv%d lookup failed", family.version))
			continue
		}
		addrs = append(addrs, found...)
	}
	for _, a := range addrs {
		if reason := netpolicy.CheckAddr(a.Unmap()); reason != netpolicy.Allowed {
			return "failing", fmt.Sprintf("The host name resolves to an address that is not public (%s).", reason)
		}
	}
	if e, hit := list.Match(t.Host, asnOf(t.ASN), addrs...); hit {
		return "failing", fmt.Sprintf("Resolves into the blocklist entry %s %s.", e.Kind, e.Value)
	}
	if len(addrs) == 0 {
		if len(notes) == 0 {
			notes = append(notes, "the host name has no address")
		}
		return "unknown", "Not checked: " + strings.Join(notes, ", ") + "."
	}
	return "ok", ""
}

// Revalidate checks one target again and stores the result. A target that
// starts failing loses its assignments at once.
func (s *Service) Revalidate(ctx context.Context, id string) (Target, error) {
	t, err := s.GetTarget(ctx, id)
	if err != nil {
		return Target{}, err
	}
	list, err := loadBlocklist(ctx, s.pool, s.now())
	if err != nil {
		return Target{}, err
	}
	return s.revalidate(ctx, t, list)
}

func (s *Service) revalidate(ctx context.Context, t Target, list *netpolicy.Blocklist) (Target, error) {
	// The lookup happens outside the transaction: it can take seconds.
	status, detail := s.validate(ctx, &t, list)
	var out Target
	notify := false
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		cur, err := lockTarget(ctx, tx, t.ID)
		if err != nil {
			return err
		}
		if cur.Host != t.Host || cur.IPVersion != t.IPVersion {
			// Edited in the meantime: the result belongs to the old host.
			out = cur
			return nil
		}
		now := s.now()
		if err := setValidation(ctx, tx, now, &cur, status, detail); err != nil {
			return err
		}
		out, err = getTarget(ctx, tx, t.ID)
		if err != nil {
			return err
		}
		if cur.Measurable() && !out.Measurable() {
			if _, err := stopAndBump(ctx, tx, now, []string{t.ID}); err != nil {
				return err
			}
		}
		notify = cur.Measurable() != out.Measurable()
		return nil
	})
	if err != nil {
		return Target{}, err
	}
	if notify {
		s.changed(ChangeTarget)
	}
	return out, nil
}

// RevalidationReport summarizes RevalidateAll.
type RevalidationReport struct {
	Checked int `json:"checked"`
	OK      int `json:"ok"`
	Failing int `json:"failing"`
	Unknown int `json:"unknown"`
	Changed int `json:"changed"`
}

// RevalidateAll checks every target that is or could become measurable
// (approved, pending or disabled, not merged).
func (s *Service) RevalidateAll(ctx context.Context) (RevalidationReport, error) {
	var report RevalidationReport
	list, err := loadBlocklist(ctx, s.pool, s.now())
	if err != nil {
		return report, err
	}
	filter := TargetFilter{Statuses: []string{StatusApproved, StatusPendingReview, StatusDisabled}, Limit: maxLimit}
	for {
		page, err := s.ListTargets(ctx, filter)
		if err != nil {
			return report, err
		}
		for _, t := range page.Items {
			if err := ctx.Err(); err != nil {
				return report, err
			}
			out, err := s.revalidate(ctx, t, list)
			if errors.Is(err, ErrNotFound) {
				continue
			}
			if err != nil {
				return report, err
			}
			report.Checked++
			switch out.ValidationStatus {
			case "ok":
				report.OK++
			case "failing":
				report.Failing++
			default:
				report.Unknown++
			}
			if out.ValidationStatus != t.ValidationStatus {
				report.Changed++
			}
		}
		if page.NextCursor == "" {
			return report, nil
		}
		filter.Cursor = page.NextCursor
	}
}

// Run revalidates all targets every interval until ctx ends. It also removes
// blocklist entries that have expired. An interval of zero selects six hours.
func (s *Service) Run(ctx context.Context, interval time.Duration) error {
	if interval <= 0 {
		interval = 6 * time.Hour
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			if n, err := s.PruneBlocklist(ctx); err != nil {
				s.log.Error("registry: prune blocklist", "error", err)
			} else if n > 0 {
				s.log.Info("registry: expired blocklist entries removed", "entries", n)
			}
			report, err := s.RevalidateAll(ctx)
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				s.log.Error("registry: revalidation", "error", err)
				continue
			}
			s.log.Info("registry: revalidation finished", "checked", report.Checked, "failing", report.Failing, "unknown", report.Unknown, "changed", report.Changed)
		}
	}
}
