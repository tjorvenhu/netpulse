package ops

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/core"
	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
	"github.com/tjorvenhu/netpulse/backend/internal/sourcecreds"
)

// SourceCredential is one credential or connection setting of an external
// source. The value of a secret slot is never returned: hint shows at most
// its last four characters.
type SourceCredential struct {
	SourceID string `json:"source_id"`
	Key      string `json:"key"`
	// Label names the slot in English.
	Label string `json:"label"`
	// Env is the environment variable that applies when nothing is stored.
	Env string `json:"env"`
	// EnvSet is true when that variable has a value in the API server
	// process, so removing a stored value falls back to it.
	EnvSet bool `json:"env_set"`
	// Secret slots are write-only.
	Secret bool `json:"secret"`
	// Required: the source cannot run without a value.
	Required bool `json:"required"`
	// Set is true when a value is active, from either origin.
	Set bool `json:"set"`
	// Origin of the active value: stored (operations center, wins),
	// environment (the variable of the API server process) or unset.
	Origin string `json:"origin"`
	// Hint is "…" and the last four characters of an active secret value of
	// at least 16 characters, else null.
	Hint *string `json:"hint"`
	// Value is the active value of a non-secret slot, else null.
	Value *string `json:"value"`
	// Unreadable is true when a stored value exists that the current secret
	// keys cannot decrypt. The source then runs with the environment value.
	Unreadable bool `json:"unreadable"`
	// Applies says when a change takes effect: next_run (next sync of the
	// source) or next_poll (next poll of the RouteViews archive).
	Applies string `json:"applies"`
	// HelpURL is where the value is created.
	HelpURL string `json:"help_url"`
	// UpdatedAt and UpdatedBy belong to the stored value, null without one.
	UpdatedAt *contract.Time   `json:"updated_at"`
	UpdatedBy *contract.IDName `json:"updated_by"`
}

// SourceCredentialInput sets a value. Secrets: 8 to 1024 characters without
// white space (surrounding white space is trimmed). The RouteViews collector
// list: directory names separated by commas or spaces, or "off".
type SourceCredentialInput struct {
	Value string `json:"value"`
}

// SourceCredentialChange is the answer to setting a value.
type SourceCredentialChange struct {
	Credential SourceCredential `json:"credential"`
	// SyncStarted is true when the source was waiting for this value and
	// a sync was started right away.
	SyncStarted bool `json:"sync_started"`
}

func (a *API) mountSourceCredentials(rt *httpx.Router) {
	route(rt, "GET", "/discovery/credentials", auth.PermSettingsRead, a.listSourceCredentials, httpx.Doc{
		Summary: "Credentials and connection settings of the external sources: where the active value comes from and a hint, never a secret value",
		Tag:     tagDiscovery, Response: []SourceCredential{}})
	route(rt, "PUT", "/discovery/sources/{id}/credentials/{key}", auth.PermSettingsWrite, a.setSourceCredential, httpx.Doc{
		Summary: "Store a credential of an external source, encrypted. It wins over the environment variable from the next run on",
		Tag:     tagDiscovery, Body: SourceCredentialInput{}, Response: SourceCredentialChange{}})
	route(rt, "DELETE", "/discovery/sources/{id}/credentials/{key}", auth.PermSettingsWrite, a.clearSourceCredential, httpx.Doc{
		Summary: "Remove a stored credential of an external source. The environment variable applies again",
		Tag:     tagDiscovery, Status: 204})
}

// sourceCredentials builds the store. Without a secret key of 32 bytes
// (tests, a broken configuration) values can be listed from the
// environment but not stored.
func (a *API) sourceCredentials() *sourcecreds.Store {
	box, err := sourcecreds.NewBox(a.d.Options.SecretKey, a.d.Options.PreviousSecretKeys...)
	if err != nil {
		box = nil
	}
	getenv := a.d.Options.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	return sourcecreds.New(sourcecreds.Deps{Pool: a.d.Pool, Box: box, Getenv: getenv, Logger: a.d.Logger})
}

func credentialView(st sourcecreds.State) SourceCredential {
	out := SourceCredential{
		SourceID: st.Slot.SourceID, Key: st.Slot.Key, Label: st.Slot.Label, Env: st.Slot.Env, Secret: st.Slot.Secret,
		Required: st.Slot.Required, Origin: string(st.Origin), Set: st.Origin != sourcecreds.OriginUnset, EnvSet: st.EnvSet,
		Unreadable: st.Unreadable, Applies: st.Slot.Applies, HelpURL: st.Slot.HelpURL,
	}
	if st.Hint != "" {
		out.Hint = &st.Hint
	}
	if !st.Slot.Secret && st.Origin != sourcecreds.OriginUnset {
		v := st.Value
		out.Value = &v
	}
	if st.UpdatedAt != nil {
		t := contract.T(*st.UpdatedAt)
		out.UpdatedAt = &t
	}
	if st.UpdatedBy != nil {
		out.UpdatedBy = &contract.IDName{ID: st.UpdatedBy.String(), Name: st.UpdatedName}
	}
	return out
}

func (a *API) listSourceCredentials(w http.ResponseWriter, r *http.Request) error {
	if _, err := a.pool(); err != nil {
		return err
	}
	states, err := a.sourceCredentials().List(r.Context())
	if err != nil {
		return err
	}
	out := make([]SourceCredential, 0, len(states))
	for _, st := range states {
		out = append(out, credentialView(st))
	}
	return httpx.OK(w, out, a.d.Meta())
}

// credentialSlot resolves {id} and {key}. Anything not in the closed list of
// slots does not exist.
func credentialSlot(r *http.Request) (sourcecreds.Slot, error) {
	slot, ok := sourcecreds.Find(r.PathValue("id"), r.PathValue("key"))
	if !ok {
		return slot, httpx.NotFound("Credential")
	}
	return slot, nil
}

func (a *API) setSourceCredential(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	slot, err := credentialSlot(r)
	if err != nil {
		return err
	}
	var in SourceCredentialInput
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	value, err := slot.Normalize(in.Value)
	if err != nil {
		return httpx.Validation("The value is not valid.", httpx.Field("value", err.Error()))
	}
	store := a.sourceCredentials()
	ctx := r.Context()
	var (
		view         SourceCredential
		syncRequired bool
	)
	err = core.InTx(ctx, pool, func(tx pgx.Tx) error {
		replaced, err := store.Set(ctx, tx, slot, value, actorID(r))
		if errors.Is(err, sourcecreds.ErrNoKey) {
			return httpx.Unavailable("The server has no valid NETPULSE_SECRET_KEY to encrypt the value.")
		}
		if err != nil {
			return err
		}
		syncRequired, err = waitingForCredential(ctx, tx, slot)
		if err != nil {
			return err
		}
		syncRequired = syncRequired && a.d.Discovery != nil
		details := map[string]any{"slot": slot.ID(), "variable": slot.Env, "replaced": replaced, "sync_requested": syncRequired}
		if !slot.Secret {
			details["value"] = value
		}
		if err := auth.AuditRequest(ctx, tx, r, "discovery.credential.set", "external_source", slot.SourceID, details); err != nil {
			return err
		}
		st, err := store.State(ctx, tx, slot)
		if err != nil {
			return err
		}
		view = credentialView(st)
		return nil
	})
	if err != nil {
		return err
	}
	if syncRequired {
		// The source was enabled but could not run without this value. The
		// sync runs on its own: a slow source must not hold the request,
		// and SyncSource survives the client going away.
		syncer, sourceID, log := a.d.Discovery, slot.SourceID, a.d.Logger
		go func() {
			if _, err := syncer.SyncSource(context.WithoutCancel(ctx), sourceID); err != nil {
				log.Warn("discovery: sync after a new credential failed", "source", sourceID, "error", err.Error())
			}
		}()
	}
	return httpx.OK(w, SourceCredentialChange{Credential: view, SyncStarted: syncRequired}, a.d.Meta())
}

// waitingForCredential reports whether the source of a discovery slot is
// enabled and was held back as "not configured" by the runner.
func waitingForCredential(ctx context.Context, tx pgx.Tx, slot sourcecreds.Slot) (bool, error) {
	if !slot.Required {
		return false, nil
	}
	var enabled bool
	var lastError string
	err := tx.QueryRow(ctx, `SELECT enabled, last_error FROM external_sources WHERE id = $1`, slot.SourceID).Scan(&enabled, &lastError)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return enabled && strings.HasPrefix(lastError, "not configured: "), nil
}

func (a *API) clearSourceCredential(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	slot, err := credentialSlot(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	store := a.sourceCredentials()
	err = core.InTx(ctx, pool, func(tx pgx.Tx) error {
		removed, err := store.Clear(ctx, tx, slot)
		if err != nil || !removed {
			return err
		}
		return auth.AuditRequest(ctx, tx, r, "discovery.credential.clear", "external_source", slot.SourceID,
			map[string]any{"slot": slot.ID(), "variable": slot.Env})
	})
	if err != nil {
		return err
	}
	return httpx.NoContent(w)
}
