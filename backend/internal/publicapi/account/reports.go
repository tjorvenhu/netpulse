package account

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

const (
	reportsPerHour   = 5
	maxReportContact = 200
	maxReportSubject = 300
	maxReportMessage = 5000
)

// ReportKinds are the values of abuse_reports.kind.
var ReportKinds = []string{"opt_out", "abuse", "data_removal", "other"}

// ReportRequest is the body of POST /reports: a request to stop measuring
// something, an abuse complaint or a request to remove data.
type ReportRequest struct {
	// Kind is one of ReportKinds.
	Kind string `json:"kind"`
	// Contact is how to reach the reporter (at most 200 characters, optional).
	Contact string `json:"contact"`
	// Subject is the host, prefix or node concerned (at most 300 characters).
	Subject string `json:"subject"`
	// Message has at most 5000 characters. Subject or message must be given.
	Message string `json:"message"`
}

// ReportReceipt confirms a report. It says nothing else about it.
type ReportReceipt struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

func (a *API) mountReports(rt *httpx.Router) {
	perIP := httpx.RateLimit(a.lim, "reports", time.Hour, httpx.PerIP(reportsPerHour))
	rt.With(perIP).Post("/reports", a.createReport, httpx.Doc{Summary: "File an opt-out, abuse or data removal report (5 per hour and address)", Tag: tagReports,
		Auth: httpx.AuthNone, Body: ReportRequest{}, Response: ReportReceipt{}, Status: http.StatusCreated})
}

// oneLine trims a single-line field and checks its length.
func oneLine(field, s string, max int) (string, *contract.ProblemField) {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > max || hasControl(s) {
		f := httpx.Field(field, fmt.Sprintf("must have at most %d characters on one line", max))
		return "", &f
	}
	return s, nil
}

func (a *API) createReport(w http.ResponseWriter, r *http.Request) error {
	if err := a.ready(); err != nil {
		return err
	}
	var in ReportRequest
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	var problems []contract.ProblemField
	add := func(p *contract.ProblemField) {
		if p != nil {
			problems = append(problems, *p)
		}
	}
	if !slices.Contains(ReportKinds, in.Kind) {
		problems = append(problems, httpx.Field("kind", "must be one of: "+strings.Join(ReportKinds, ", ")))
	}
	contact, p := oneLine("contact", in.Contact, maxReportContact)
	add(p)
	subject, p := oneLine("subject", in.Subject, maxReportSubject)
	add(p)
	// Line breaks and tabs belong to a message, other control characters
	// (NUL above all, which PostgreSQL cannot store) do not.
	message := strings.TrimSpace(in.Message)
	switch {
	case utf8.RuneCountInString(message) > maxReportMessage:
		problems = append(problems, httpx.Field("message", fmt.Sprintf("must have at most %d characters", maxReportMessage)))
	case strings.ContainsFunc(message, func(c rune) bool { return unicode.IsControl(c) && c != '\n' && c != '\r' && c != '\t' }):
		problems = append(problems, httpx.Field("message", "must not contain control characters"))
	case message == "" && strings.TrimSpace(in.Subject) == "":
		problems = append(problems, httpx.Field("message", "say what the report is about: subject or message is required"))
	}
	if len(problems) > 0 {
		return httpx.Validation("The report is not valid.", problems...)
	}
	id, err := newID()
	if err != nil {
		return err
	}
	const status = "open"
	err = a.inTx(r.Context(), func(tx pgx.Tx) error {
		ctx := r.Context()
		if _, err := tx.Exec(ctx, `INSERT INTO abuse_reports (id, kind, status, contact, subject, message, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $7)`, id, in.Kind, status, contact, subject, message, a.d.Clock()); err != nil {
			return fmt.Errorf("account: store report: %w", err)
		}
		// Contact and message stay out of the audit log: they are personal
		// data of somebody without an account.
		return auth.AuditRequest(ctx, tx, r, "report.create", "abuse_report", id.String(), map[string]any{"kind": in.Kind, "subject": subject})
	})
	if err != nil {
		return err
	}
	return httpx.Created(w, ReportReceipt{ID: id.String(), Status: status}, a.meta())
}
