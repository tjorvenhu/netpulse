package manage

import (
	"bytes"
	"encoding/json"
	"math"
	"net/http"
	"sort"
	"strconv"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/nodectl"
	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

const tagSettings = "Settings"

// Setting is one row of system_settings with what the API knows about it.
type Setting struct {
	Key string `json:"key"`
	// Value is null while the row does not exist: the component that reads
	// the setting then uses its built-in default.
	Value json.RawMessage `json:"value"`
	// Default is null where the default is defined by the component that
	// reads the setting, not by the API.
	Default     json.RawMessage `json:"default"`
	Type        string          `json:"type"` // boolean, integer, object
	Description string          `json:"description"`
	Editable    bool            `json:"editable"`
	// ReadOnlyReason says where a setting that is not editable here is changed.
	ReadOnlyReason string         `json:"read_only_reason"`
	AffectsPlans   bool           `json:"affects_plans"`
	UpdatedAt      *contract.Time `json:"updated_at"`
	UpdatedBy      *string        `json:"updated_by"`
}

// settingDef describes a known key. check validates a new value and returns
// it in normalized JSON.
type settingDef struct {
	key          string
	typ          string
	description  string
	def          string // JSON, "" when another component owns the default
	readOnly     string
	affectsPlans bool
	check        func(raw json.RawMessage) (json.RawMessage, string)
}

func checkBool(raw json.RawMessage) (json.RawMessage, string) {
	// Decoding null into a bool succeeds and leaves false, so compare the text.
	switch string(bytes.TrimSpace(raw)) {
	case "true", "false":
		return json.RawMessage(bytes.TrimSpace(raw)), ""
	}
	return nil, "must be true or false"
}

func checkInt(min, max int) func(json.RawMessage) (json.RawMessage, string) {
	return func(raw json.RawMessage) (json.RawMessage, string) {
		var v json.Number
		if err := strictJSON(raw, &v); err != nil || len(raw) > 0 && raw[0] == '"' {
			return nil, "must be an integer between " + strconv.Itoa(min) + " and " + strconv.Itoa(max)
		}
		n, err := strconv.Atoi(v.String())
		if err != nil || n < min || n > max {
			return nil, "must be an integer between " + strconv.Itoa(min) + " and " + strconv.Itoa(max)
		}
		return json.RawMessage(strconv.Itoa(n)), ""
	}
}

// buckets are the scheduler buckets of the contract (SchedulerBucket).
var buckets = []string{"regional", "global_reference", "supra_regional", "diagnostic", "node_to_node"}

func checkShares(raw json.RawMessage) (json.RawMessage, string) {
	const msg = "must be an object with exactly the keys regional, global_reference, supra_regional, diagnostic, node_to_node and values from 0 to 1 that sum to 1"
	var v map[string]float64
	if err := strictJSON(raw, &v); err != nil || len(v) != len(buckets) {
		return nil, msg
	}
	sum := 0.0
	for _, b := range buckets {
		s, ok := v[b]
		if !ok || math.IsNaN(s) || s < 0 || s > 1 {
			return nil, msg
		}
		sum += s
	}
	if math.Abs(sum-1) > 0.001 {
		return nil, msg
	}
	out, _ := json.Marshal(v)
	return out, ""
}

func strictJSON(raw json.RawMessage, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if dec.More() {
		return httpx.Validation("trailing data")
	}
	return nil
}

const (
	viaScheduler = "Changed with POST /scheduler/emergency-stop and POST /scheduler/resume, which also reach the nodes."
	viaStorage   = "Changed with PATCH /storage/retention, which also alters the ClickHouse table TTLs."
)

// settingDefs lists every key the API knows, in display order. A key that is
// not listed cannot be written.
var settingDefs = []settingDef{
	{key: "scheduler.enabled", typ: "boolean", affectsPlans: true, check: checkBool,
		description: "Whether the scheduler assigns measurements."},
	{key: "scheduler.emergency_stop", typ: "boolean", readOnly: viaScheduler, affectsPlans: true,
		description: "Emergency stop: while true, no node measures."},
	{key: "scheduler.bucket_shares", typ: "object", affectsPlans: true, check: checkShares,
		description: "Share of each node's budget per scheduler bucket. The values sum to 1."},
	{key: "scheduler.interval_sec", typ: "integer", affectsPlans: true, check: checkInt(10, 3600),
		description: "Seconds between scheduler runs."},
	{key: "enrollment.public_enabled", typ: "boolean", check: checkBool,
		description: "Whether nodes can enroll without an enrollment token."},
	{key: "agent.heartbeat_interval_sec", typ: "integer", affectsPlans: true, check: checkInt(10, 600),
		description: "Seconds between heartbeats of an agent."},
	// A value of 1 would publish single community nodes as their own cell.
	{key: "public.min_cell_nodes", typ: "integer", def: "3", check: checkInt(2, 50),
		description: "Smallest number of community nodes a public grid cell may show. Smaller cells are merged (docs/api/privacy-aggregation.md)."},
	{key: "retention.raw_days", typ: "integer", readOnly: viaStorage, description: "Days raw measurements are kept."},
	{key: "retention.agg_1m_days", typ: "integer", readOnly: viaStorage, description: "Days the 1 minute rollup is kept."},
	{key: "retention.agg_5m_days", typ: "integer", readOnly: viaStorage, description: "Days the 5 minute rollup is kept."},
	{key: "retention.agg_1h_days", typ: "integer", readOnly: viaStorage, description: "Days the 1 hour rollup is kept."},
}

func settingDefOf(key string) *settingDef {
	for i := range settingDefs {
		if settingDefs[i].key == key {
			return &settingDefs[i]
		}
	}
	return nil
}

func (a *API) mountSettings(rt *httpx.Router) {
	route(rt, "GET", "/settings", auth.PermSettingsRead, a.getSettings, httpx.Doc{Summary: "System settings with type, default and where they are changed",
		Tag: tagSettings, Response: []Setting{}})
	route(rt, "PATCH", "/settings", auth.PermSettingsWrite, a.patchSettings, httpx.Doc{Summary: "Change system settings (object of key to value, all or nothing)",
		Tag: tagSettings, Body: map[string]any{}, Response: []Setting{}})
}

func loadSettings(r *http.Request, q auth.Querier) ([]Setting, error) {
	rows, err := q.Query(r.Context(), `SELECT key, value, updated_at, updated_by FROM system_settings`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type stored struct {
		value []byte
		at    contract.Time
		by    *uuid.UUID
	}
	have := map[string]stored{}
	for rows.Next() {
		var k string
		var s stored
		if err := rows.Scan(&k, &s.value, &s.at, &s.by); err != nil {
			return nil, err
		}
		have[k] = s
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	null := json.RawMessage("null")
	out := make([]Setting, 0, len(settingDefs))
	for _, d := range settingDefs {
		s := Setting{Key: d.key, Value: null, Default: null, Type: d.typ, Description: d.description,
			Editable: d.readOnly == "", ReadOnlyReason: d.readOnly, AffectsPlans: d.affectsPlans}
		if d.def != "" {
			s.Default = json.RawMessage(d.def)
		}
		if st, ok := have[d.key]; ok {
			at := st.at
			s.Value, s.UpdatedAt, s.UpdatedBy = st.value, &at, uuidString(st.by)
		}
		out = append(out, s)
	}
	return out, nil
}

func (a *API) getSettings(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	out, err := loadSettings(r, pool)
	if err != nil {
		return err
	}
	return httpx.OK(w, out, a.d.Meta())
}

func (a *API) patchSettings(w http.ResponseWriter, r *http.Request) error {
	var in map[string]json.RawMessage
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if len(in) == 0 {
		return httpx.Validation("Nothing to change.")
	}
	keys := make([]string, 0, len(in))
	for k := range in {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	values := map[string]json.RawMessage{}
	var fields []contract.ProblemField
	for _, k := range keys {
		d := settingDefOf(k)
		switch {
		case d == nil:
			fields = append(fields, httpx.Field(k, "is not a known setting"))
		case d.readOnly != "":
			fields = append(fields, httpx.Field(k, "cannot be changed here. "+d.readOnly))
		default:
			v, msg := d.check(in[k])
			if msg != "" {
				fields = append(fields, httpx.Field(k, msg))
				continue
			}
			values[k] = v
		}
	}
	if len(fields) > 0 {
		return httpx.Validation("The settings were not changed.", fields...)
	}
	actor := auth.MustIdentity(r)
	var out []Setting
	err := a.inTx(r.Context(), func(tx pgx.Tx) error {
		ctx := r.Context()
		// One writer at a time: the before values of the audit row are exact.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('system_settings'))`); err != nil {
			return err
		}
		before, after := map[string]any{}, map[string]any{}
		bump := false
		now := a.d.Clock()
		for _, k := range keys {
			var old []byte
			err := tx.QueryRow(ctx, `SELECT value FROM system_settings WHERE key = $1`, k).Scan(&old)
			if err != nil && err != pgx.ErrNoRows {
				return err
			}
			var ov, nv any
			if old != nil {
				_ = json.Unmarshal(old, &ov)
			}
			_ = json.Unmarshal(values[k], &nv)
			before[k], after[k] = ov, nv
			if _, err := tx.Exec(ctx, `INSERT INTO system_settings (key, value, updated_at, updated_by) VALUES ($1, $2, $3, $4)
				ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = EXCLUDED.updated_at, updated_by = EXCLUDED.updated_by`,
				k, []byte(values[k]), now, actor.UserID); err != nil {
				return err
			}
		}
		diff := auth.Diff(before, after)
		for k := range diff {
			if d := settingDefOf(k); d != nil && d.affectsPlans {
				bump = true
			}
		}
		if bump {
			if _, err := nodectl.BumpAllPlans(ctx, tx); err != nil {
				return err
			}
		}
		if err := auth.AuditRequest(ctx, tx, r, "settings.update", "system_settings", "", diff); err != nil {
			return err
		}
		var err error
		out, err = loadSettings(r, tx)
		return err
	})
	if err != nil {
		return err
	}
	return httpx.OK(w, out, a.d.Meta())
}
