package community

import (
	"encoding/json"
	"testing"
)

func TestDisplayNameRefusesReservedNames(t *testing.T) {
	w := newWorld(t, func(d *Deps) { d.Options.ProfileWritesPerMinute = 1000 })
	alice := w.user("alice", 400*day)
	const route = "/api/v1/me/contributor/profile"
	put := func(body map[string]any) response { return w.call("PUT", route, body, asUser(alice)) }
	put(map[string]any{"handle": "night-owl", "display_name": "Night Owl"}).want(201)
	w.exec(`INSERT INTO reserved_handles (handle, reason) VALUES ('partner-lab', 'Partner')`)

	for _, tc := range []struct{ name, code string }{
		{"аdmin", "reserved_name"},         // Cyrillic а
		{"ＳＵＰＰＯＲＴ", "reserved_name"},       // fullwidth
		{"Ädmin", "reserved_name"},         // diacritic
		{"adm1n", "reserved_name"},         // leet
		{"n3tpulse fan", "reserved_name"},  // brand
		{"s u p p o r t", "reserved_name"}, // spaced letters
		{"0fficial", "reserved_name"},
		{"Partner Lab", "reserved_name"}, // row of reserved_handles
		{"Settings", "reserved_name"},    // seeded row
		{"Sh1t", "name_not_allowed"},
	} {
		r := put(map[string]any{"display_name": tc.name})
		if r.Status != 400 {
			t.Errorf("%q: status %d, body %s", tc.name, r.Status, r.Body)
			continue
		}
		var p struct {
			Errors []struct{ Field, Message, Code string }
		}
		if err := json.Unmarshal(r.Body, &p); err != nil || len(p.Errors) != 1 {
			t.Errorf("%q: body %s", tc.name, r.Body)
			continue
		}
		if e := p.Errors[0]; e.Field != "display_name" || e.Code != tc.code || e.Message == "" {
			t.Errorf("%q: field error %+v", tc.name, e)
		}
	}
	for _, name := range []string{"Modesty", "Nocturne", "New York Lab", "Jürgen Müller", "Олег"} {
		put(map[string]any{"display_name": name}).want(200)
	}
	// A name that passed before stays, even after the list grew.
	put(map[string]any{"display_name": "Owl Lab"}).want(200)
	w.exec(`INSERT INTO reserved_handles (handle, reason) VALUES ('owl-lab', 'Partner')`)
	put(map[string]any{"display_name": "Owl Lab", "bio": "still here"}).want(200)
	put(map[string]any{"display_name": "Owl-Lab"}).problem(400, "validation")
}
