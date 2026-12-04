package account

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"
)

const (
	hookPath    = "/services/T000/SECRETPATH123"
	hookURL     = "https://hooks.example.com" + hookPath
	hookSecret  = "s3cr3t-bearer-value"
	matrixToken = "syt_tokenvalue_ABC"
)

var channelSecrets = []string{hookPath, "SECRETPATH123", hookSecret, matrixToken, "OTHERPATH456"}

func webhook(name string) map[string]any {
	return map[string]any{"name": name, "kind": "webhook", "config": map[string]any{"url": hookURL, "secret": hookSecret}}
}

// snapshot is a fingerprint of all rows of a user in a table.
func (e *env) snapshot(table, owner string) string {
	e.t.Helper()
	var s *string
	if err := e.pool.QueryRow(context.Background(), `SELECT string_agg(t::text, '|' ORDER BY t.id) FROM `+table+` t WHERE owner_user_id = $1`, owner).Scan(&s); err != nil {
		e.t.Fatal(err)
	}
	if s == nil {
		return ""
	}
	return *s
}

func TestChannels(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()
	aliceID := e.user("alice@example.org", "contributor")
	a := e.login("alice@example.org")

	hook := data(a.must(201, "POST", "/me/notifications/channels", webhook(" Ops hook ")))
	hookID := hook["id"].(string)
	if hook["name"] != "Ops hook" || hook["kind"] != "webhook" || hook["config_summary"] != "hooks.example.com" ||
		hook["enabled"] != true || hook["verified_at"] != nil || hook["config"] != nil || hook["config_enc"] != nil {
		t.Fatalf("created channel: %v", hook)
	}
	matrix := data(a.must(201, "POST", "/me/notifications/channels", map[string]any{"name": "Room", "kind": "matrix", "enabled": false,
		"config": map[string]any{"homeserver": "https://matrix.example.org", "room_id": "!abc:example.org", "access_token": matrixToken}}))
	if matrix["config_summary"] != "!abc:example.org on matrix.example.org" || matrix["enabled"] != false {
		t.Fatalf("matrix channel: %v", matrix)
	}
	mail := data(a.must(201, "POST", "/me/notifications/channels", map[string]any{"name": "Mail", "kind": "email",
		"config": map[string]any{"address": "Alerts@Example.org", "url": hookURL}}))
	if mail["config_summary"] != "alerts@example.org" {
		t.Fatalf("email channel: %v", mail)
	}

	// At rest the config is ciphertext.
	rows, err := e.pool.Query(ctx, `SELECT config_enc FROM notification_channels WHERE owner_user_id = $1`, aliceID)
	if err != nil {
		t.Fatal(err)
	}
	var stored int
	for rows.Next() {
		var enc []byte
		if err := rows.Scan(&enc); err != nil {
			t.Fatal(err)
		}
		stored++
		for _, s := range append(channelSecrets, "hooks.example.com", "matrix.example.org", "alerts@example.org") {
			if bytes.Contains(enc, []byte(s)) {
				t.Fatalf("config_enc contains %q in the clear", s)
			}
		}
	}
	rows.Close()
	if stored != 3 {
		t.Fatalf("stored channels: %d", stored)
	}

	if l := list(a.must(200, "GET", "/me/notifications/channels", nil)); len(l) != 3 || l[0].(map[string]any)["config_summary"] != "hooks.example.com" {
		t.Fatalf("list: %v", l)
	}

	// Name and switch change without touching the verification.
	if _, err := e.pool.Exec(ctx, `UPDATE notification_channels SET verified_at = now(), last_error = $2 WHERE id = $1`, hookID,
		`Post "`+hookURL+`": 403 Forbidden (token `+hookSecret+`)`); err != nil {
		t.Fatal(err)
	}
	renamed := data(a.must(200, "PATCH", "/me/notifications/channels/"+hookID, map[string]any{"name": "Pager", "enabled": false, "kind": "webhook"}))
	if renamed["name"] != "Pager" || renamed["enabled"] != false || renamed["verified_at"] == nil || renamed["config_summary"] != "hooks.example.com" {
		t.Fatalf("renamed channel: %v", renamed)
	}
	// The sender's error text quoted the URL and the token: both are cut out.
	if le, _ := renamed["last_error"].(string); !strings.Contains(le, "403 Forbidden") || !strings.Contains(le, "[redacted]") {
		t.Fatalf("last_error: %q", le)
	}
	if n := e.count(`SELECT count(*) FROM audit_logs WHERE action = 'notification_channel.update' AND entity_id = $1
		AND details->'name'->>'to' = 'Pager' AND details->'enabled'->>'to' = 'false' AND NOT details ? 'config_replaced'`, hookID); n != 1 {
		t.Fatalf("audit row of the rename: %d", n)
	}

	// A new config replaces the old one and needs a new verification.
	replaced := data(a.must(200, "PATCH", "/me/notifications/channels/"+hookID, map[string]any{"config": map[string]any{"url": "https://new.example.net/hook/OTHERPATH456"}}))
	if replaced["config_summary"] != "new.example.net" || replaced["verified_at"] != nil || replaced["name"] != "Pager" || replaced["last_error"] != "" {
		t.Fatalf("replaced config: %v", replaced)
	}
	if n := e.count(`SELECT count(*) FROM audit_logs WHERE action = 'notification_channel.update' AND entity_id = $1 AND details->>'config_replaced' = 'true'`, hookID); n != 1 {
		t.Fatalf("audit row of the config change: %d", n)
	}

	for name, tc := range map[string]struct {
		body   any
		fields string
	}{
		"kind change": {map[string]any{"kind": "slack", "name": "x"}, "kind"},
		"bad config":  {map[string]any{"config": map[string]any{"url": "http://plain.example.com/x"}}, "config.url"},
		"blank name":  {map[string]any{"name": " "}, "name"},
		"nothing":     {map[string]any{}, ""},
		"kind only":   {map[string]any{"kind": "webhook"}, ""},
	} {
		rec, body := a.do("PATCH", "/me/notifications/channels/"+hookID, tc.body)
		if rec.Code != 400 || problemCode(body) != "validation" || problemFields(body) != tc.fields {
			t.Errorf("patch %s: %d %v", name, rec.Code, body)
		}
	}

	// Deleting a channel takes its rules along.
	a.must(201, "POST", "/me/notifications/rules", map[string]any{"name": "r", "channel_id": hookID})
	a.must(204, "DELETE", "/me/notifications/channels/"+hookID, nil)
	a.must(404, "DELETE", "/me/notifications/channels/"+hookID, nil)
	a.must(404, "PATCH", "/me/notifications/channels/"+hookID, map[string]any{"name": "x"})
	if n := e.count(`SELECT count(*) FROM notification_rules`); n != 0 {
		t.Fatalf("rules after the channel was deleted: %d", n)
	}
	if n := e.count(`SELECT count(*) FROM audit_logs WHERE action = 'notification_channel.delete' AND entity_id = $1 AND details->>'rules_deleted' = '1'`, hookID); n != 1 {
		t.Fatalf("audit row of the delete: %d", n)
	}

	// No response and no audit row ever carried a secret part of a config.
	for _, s := range channelSecrets {
		if strings.Contains(a.seen.String(), s) {
			t.Errorf("a response contains %q", s)
		}
		if n := e.count(`SELECT count(*) FROM audit_logs WHERE details::text LIKE '%' || $1 || '%'`, s); n != 0 {
			t.Errorf("the audit log contains %q", s)
		}
	}
	if n := e.count(`SELECT count(*) FROM audit_logs WHERE action LIKE 'notification_channel.%' AND actor_id = $1`, aliceID); n != 6 {
		t.Fatalf("channel audit rows: %d", n)
	}
}

func TestChannelValidationAndCap(t *testing.T) {
	e := newEnv(t, nil)
	e.user("alice@example.org", "contributor")
	a := e.login("alice@example.org")

	cfg := func(kind string, c map[string]any) map[string]any {
		return map[string]any{"name": "c", "kind": kind, "config": c}
	}
	for name, tc := range map[string]struct {
		body   any
		fields string
	}{
		"plain http":        {cfg("webhook", map[string]any{"url": "http://hooks.example.com/x", "secret": hookSecret}), "config.url"},
		"localhost":         {cfg("slack", map[string]any{"url": "https://localhost/x"}), "config.url"},
		"private address":   {cfg("discord", map[string]any{"url": "https://10.0.0.5/x"}), "config.url"},
		"url credentials":   {cfg("webhook", map[string]any{"url": "https://user:pw@hooks.example.com/x", "secret": hookSecret}), "config.url"},
		"no config":         {map[string]any{"name": "c", "kind": "webhook"}, "config.url,config.secret"},
		"short secret":      {cfg("webhook", map[string]any{"url": hookURL, "secret": "short"}), "config.secret"},
		"bad address":       {cfg("email", map[string]any{"address": "not an address"}), "config.address"},
		"matrix incomplete": {cfg("matrix", map[string]any{"homeserver": "https://matrix.example.org", "room_id": "room"}), "config.room_id,config.access_token"},
		"unknown kind":      {cfg("sms", map[string]any{"url": hookURL}), "kind"},
		"no kind":           {map[string]any{"name": "c", "config": map[string]any{"url": hookURL}}, "kind"},
		"no name":           {map[string]any{"kind": "webhook", "config": map[string]any{"url": hookURL, "secret": hookSecret}}, "name"},
		"name and config":   {map[string]any{"name": "line\nbreak", "kind": "webhook", "config": map[string]any{"url": "ftp://x", "secret": hookSecret}}, "name,config.url"},
		"config no object":  {`{"name":"c","kind":"webhook","config":"https://hooks.example.com/x"}`, ""},
	} {
		rec, body := a.do("POST", "/me/notifications/channels", tc.body)
		if rec.Code != 400 || problemCode(body) != "validation" || problemFields(body) != tc.fields {
			t.Errorf("%s: %d %v", name, rec.Code, body)
		}
	}
	if n := e.count(`SELECT count(*) FROM notification_channels`); n != 0 {
		t.Fatalf("refused requests created %d channels", n)
	}

	for i := 0; i < maxChannelsPerUser; i++ {
		a.must(201, "POST", "/me/notifications/channels", webhook(fmt.Sprintf("hook %d", i)))
	}
	if rec, body := a.do("POST", "/me/notifications/channels", webhook("one too many")); rec.Code != 409 || problemCode(body) != "conflict" {
		t.Fatalf("eleventh channel: %d %v", rec.Code, body)
	}
	if l := list(a.must(200, "GET", "/me/notifications/channels", nil)); len(l) != maxChannelsPerUser {
		t.Fatalf("list: %d channels", len(l))
	}
}

func TestChannelsNeedTheSecretKey(t *testing.T) {
	e := newEnv(t, func(d *Deps) { d.SecretKey = nil })
	e.user("alice@example.org", "contributor")
	a := e.login("alice@example.org")
	for _, req := range [][2]string{{"GET", "/me/notifications/channels"}, {"POST", "/me/notifications/channels"},
		{"PATCH", "/me/notifications/channels/" + withID("{id}")}, {"DELETE", "/me/notifications/channels/" + withID("{id}")}} {
		if rec, body := a.do(req[0], req[1], webhook("x")); rec.Code != 503 || problemCode(body) != "unavailable" {
			t.Errorf("%s %s without the key: %d %v", req[0], req[1], rec.Code, body)
		}
	}
	// Rules do not depend on it.
	a.must(200, "GET", "/me/notifications/rules", nil)
}

func TestRules(t *testing.T) {
	e := newEnv(t, nil)
	aliceID := e.user("alice@example.org", "contributor")
	a := e.login("alice@example.org")
	ch := data(a.must(201, "POST", "/me/notifications/channels", webhook("hook")))["id"].(string)
	ch2 := data(a.must(201, "POST", "/me/notifications/channels", webhook("second")))["id"].(string)

	// Defaults.
	plain := data(a.must(201, "POST", "/me/notifications/rules", map[string]any{"name": " Everything ", "channel_id": ch}))
	if plain["name"] != "Everything" || plain["channel_id"] != ch || plain["enabled"] != true || plain["cooldown_sec"] != float64(900) ||
		plain["digest"] != "immediate" || fmt.Sprint(plain["filter"]) != "map[asns:[] categories:[] countries:[] events:[] min_severity:<nil> providers:[]]" {
		t.Fatalf("rule with defaults: %v", plain)
	}

	// A full filter is normalized.
	full := data(a.must(201, "POST", "/me/notifications/rules", map[string]any{"name": "DE outages", "channel_id": ch, "enabled": false,
		"cooldown_sec": 60, "digest": "hourly", "filter": map[string]any{
			"events": []string{"incident.created", "incident.resolved", "incident.created"}, "min_severity": "major",
			"categories": []string{"isp_outage", "packet_loss"}, "countries": []string{"de", "AT", "DE"},
			"asns": []int64{3320, 3320, 4294967295}, "providers": []string{"Cloudflare", "deutsche-telekom"}}}))
	ruleID := full["id"].(string)
	want := "map[asns:[3320 4.294967295e+09] categories:[isp_outage packet_loss] countries:[DE AT] events:[incident.created incident.resolved] min_severity:major providers:[cloudflare deutsche-telekom]]"
	if fmt.Sprint(full["filter"]) != want || full["cooldown_sec"] != float64(60) || full["digest"] != "hourly" || full["enabled"] != false {
		t.Fatalf("rule with a filter:\n%v\n%s", full["filter"], want)
	}
	if n := e.count(`SELECT count(*) FROM notification_rules WHERE id = $1 AND owner_user_id = $2 AND filter->'countries' = '["DE","AT"]'::jsonb
		AND filter->>'min_severity' = 'major'`, ruleID, aliceID); n != 1 {
		t.Fatal("the stored filter is not the normalized one")
	}
	if l := list(a.must(200, "GET", "/me/notifications/rules", nil)); len(l) != 2 || l[1].(map[string]any)["id"] != ruleID {
		t.Fatalf("list: %v", l)
	}

	rule := func(extra map[string]any) map[string]any {
		m := map[string]any{"name": "r", "channel_id": ch}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	filter := func(f map[string]any) map[string]any { return rule(map[string]any{"filter": f}) }
	bad := map[string]struct {
		body   any
		fields string
	}{
		"unknown filter key": {filter(map[string]any{"severity": "major"}), "filter"},
		"filter no object":   {rule(map[string]any{"filter": []string{"incident.created"}}), "filter"},
		"unknown event":      {filter(map[string]any{"events": []string{"node.offline"}}), "filter.events"},
		"unknown severity":   {filter(map[string]any{"min_severity": "catastrophic"}), "filter.min_severity"},
		"unknown category":   {filter(map[string]any{"categories": []string{"solar_flare"}}), "filter.categories"},
		"bad country":        {filter(map[string]any{"countries": []string{"DEU"}}), "filter.countries"},
		"bad asn":            {filter(map[string]any{"asns": []int64{0}}), "filter.asns"},
		"asn too large":      {filter(map[string]any{"asns": []int64{4294967296}}), "filter.asns"},
		"bad provider":       {filter(map[string]any{"providers": []string{"Deutsche Telekom"}}), "filter.providers"},
		"several at once":    {filter(map[string]any{"events": []string{"x"}, "countries": []string{"1"}}), "filter.events,filter.countries"},
		"cooldown too short": {rule(map[string]any{"cooldown_sec": 59}), "cooldown_sec"},
		"cooldown too long":  {rule(map[string]any{"cooldown_sec": 86401}), "cooldown_sec"},
		"unknown digest":     {rule(map[string]any{"digest": "weekly"}), "digest"},
		"no name":            {map[string]any{"channel_id": ch}, "name"},
		"no channel":         {map[string]any{"name": "r"}, "channel_id"},
		"unknown channel":    {map[string]any{"name": "r", "channel_id": withID("{id}")}, "channel_id"},
	}
	for name, tc := range bad {
		rec, body := a.do("POST", "/me/notifications/rules", tc.body)
		if rec.Code != 400 || problemCode(body) != "validation" || problemFields(body) != tc.fields {
			t.Errorf("create, %s: %d %v", name, rec.Code, body)
		}
		if _, isMap := tc.body.(map[string]any); !isMap || name == "no name" || name == "no channel" {
			continue
		}
		patch := map[string]any{}
		for k, v := range tc.body.(map[string]any) {
			if k != "name" && (k != "channel_id" || name == "unknown channel") {
				patch[k] = v
			}
		}
		rec, body = a.do("PATCH", "/me/notifications/rules/"+ruleID, patch)
		if rec.Code != 400 || problemCode(body) != "validation" || problemFields(body) != tc.fields {
			t.Errorf("patch, %s: %d %v", name, rec.Code, body)
		}
	}
	if n := e.count(`SELECT count(*) FROM notification_rules`); n != 2 {
		t.Fatalf("refused requests created rules: %d", n)
	}
	if rec, body := a.do("PATCH", "/me/notifications/rules/"+ruleID, map[string]any{}); rec.Code != 400 {
		t.Fatalf("empty patch: %d %v", rec.Code, body)
	}

	// Patch: absent fields stay, a filter replaces the whole filter.
	patched := data(a.must(200, "PATCH", "/me/notifications/rules/"+ruleID, map[string]any{"cooldown_sec": 86400, "enabled": true, "channel_id": ch2,
		"filter": map[string]any{"min_severity": "minor"}}))
	if patched["name"] != "DE outages" || patched["digest"] != "hourly" || patched["cooldown_sec"] != float64(86400) || patched["enabled"] != true ||
		patched["channel_id"] != ch2 || fmt.Sprint(patched["filter"]) != "map[asns:[] categories:[] countries:[] events:[] min_severity:minor providers:[]]" {
		t.Fatalf("patched rule: %v", patched)
	}
	if n := e.count(`SELECT count(*) FROM audit_logs WHERE action = 'notification_rule.update' AND entity_id = $1 AND actor_id = $2
		AND details->'cooldown_sec'->>'from' = '60' AND details->'cooldown_sec'->>'to' = '86400' AND details->'channel_id'->>'to' = $3
		AND details ? 'filter' AND NOT details ? 'name'`, ruleID, aliceID, ch2); n != 1 {
		t.Fatalf("audit row of the patch: %d", n)
	}

	a.must(204, "DELETE", "/me/notifications/rules/"+ruleID, nil)
	a.must(404, "DELETE", "/me/notifications/rules/"+ruleID, nil)
	a.must(404, "PATCH", "/me/notifications/rules/"+ruleID, map[string]any{"name": "x"})
	if n := e.count(`SELECT count(*) FROM audit_logs WHERE action IN ('notification_rule.create', 'notification_rule.delete') AND actor_id = $1`, aliceID); n != 3 {
		t.Fatalf("audit rows of create and delete: %d", n)
	}

	// At most 50 rules.
	for i := 1; i < maxRulesPerUser; i++ {
		a.must(201, "POST", "/me/notifications/rules", rule(map[string]any{"name": fmt.Sprintf("rule %d", i)}))
	}
	if rec, body := a.do("POST", "/me/notifications/rules", rule(nil)); rec.Code != 409 || problemCode(body) != "conflict" {
		t.Fatalf("rule 51: %d %v", rec.Code, body)
	}
	if l := list(a.must(200, "GET", "/me/notifications/rules", nil)); len(l) != maxRulesPerUser {
		t.Fatalf("list: %d rules", len(l))
	}
}

func TestNotificationsOfAnotherUser(t *testing.T) {
	e := newEnv(t, nil)
	e.user("alice@example.org", "contributor")
	bobID := e.user("bob@example.org", "contributor").String()
	a, b := e.login("alice@example.org"), e.login("bob@example.org")

	bobChannel := data(b.must(201, "POST", "/me/notifications/channels", webhook("bob private hook")))["id"].(string)
	bobRule := data(b.must(201, "POST", "/me/notifications/rules", map[string]any{"name": "bob private rule", "channel_id": bobChannel}))["id"].(string)
	aliceChannel := data(a.must(201, "POST", "/me/notifications/channels", map[string]any{"name": "alice mail", "kind": "email",
		"config": map[string]any{"address": "alice@example.org"}}))["id"].(string)
	aliceRule := data(a.must(201, "POST", "/me/notifications/rules", map[string]any{"name": "alice rule", "channel_id": aliceChannel}))["id"].(string)
	channelsBefore, rulesBefore := e.snapshot("notification_channels", bobID), e.snapshot("notification_rules", bobID)
	auditBefore := e.count(`SELECT count(*) FROM audit_logs`)

	if l := list(a.must(200, "GET", "/me/notifications/channels", nil)); len(l) != 1 {
		t.Fatalf("alice's channels: %v", l)
	}
	if l := list(a.must(200, "GET", "/me/notifications/rules", nil)); len(l) != 1 {
		t.Fatalf("alice's rules: %v", l)
	}
	a.must(404, "PATCH", "/me/notifications/channels/"+bobChannel, map[string]any{"name": "taken", "enabled": false})
	a.must(404, "PATCH", "/me/notifications/channels/"+bobChannel, map[string]any{"config": map[string]any{"url": "https://evil.example.com/x"}})
	a.must(404, "DELETE", "/me/notifications/channels/"+bobChannel, nil)
	a.must(404, "PATCH", "/me/notifications/rules/"+bobRule, map[string]any{"name": "taken", "channel_id": aliceChannel})
	a.must(404, "DELETE", "/me/notifications/rules/"+bobRule, nil)

	// A rule of alice cannot point to a channel of bob, neither at creation
	// nor later. The answer is the one for a channel that does not exist.
	rec, body := a.do("POST", "/me/notifications/rules", map[string]any{"name": "leech", "channel_id": bobChannel})
	if rec.Code != 400 || problemFields(body) != "channel_id" {
		t.Fatalf("rule on a foreign channel: %d %v", rec.Code, body)
	}
	_, unknown := a.do("POST", "/me/notifications/rules", map[string]any{"name": "leech", "channel_id": withID("{id}")})
	if fmt.Sprint(body["detail"], body["errors"]) != fmt.Sprint(unknown["detail"], unknown["errors"]) {
		t.Fatalf("a foreign channel is distinguishable from an unknown one: %v / %v", body, unknown)
	}
	rec, body = a.do("PATCH", "/me/notifications/rules/"+aliceRule, map[string]any{"channel_id": bobChannel})
	if rec.Code != 400 || problemFields(body) != "channel_id" {
		t.Fatalf("moving a rule to a foreign channel: %d %v", rec.Code, body)
	}

	if e.snapshot("notification_channels", bobID) != channelsBefore || e.snapshot("notification_rules", bobID) != rulesBefore {
		t.Fatal("bob's rows changed")
	}
	if n := e.count(`SELECT count(*) FROM notification_rules WHERE channel_id = $1`, bobChannel); n != 1 {
		t.Fatalf("rules on bob's channel: %d", n)
	}
	if n := e.count(`SELECT count(*) FROM notification_rules WHERE id = $1 AND channel_id = $2`, aliceRule, aliceChannel); n != 1 {
		t.Fatal("alice's rule moved")
	}
	if n := e.count(`SELECT count(*) FROM audit_logs`); n != auditBefore {
		t.Fatalf("refused requests wrote %d audit rows", n-auditBefore)
	}
	for _, s := range []string{"bob private", bobRule, "hooks.example.com"} {
		if strings.Contains(a.seen.String(), s) {
			t.Errorf("a response to alice contains %q", s)
		}
	}
}
