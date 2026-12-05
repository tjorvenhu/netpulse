package adminapi

import (
	"encoding/json"
	"reflect"
	"sort"
	"strings"
	"testing"
	"unicode/utf8"
)

// FuzzNodeAction feeds the body of POST /nodes/{id}/actions and the action of
// POST /nodes/bulk through normalize, the part of both handlers that runs
// before the database. go test runs the seeds only;
// .github/workflows/fuzz.yml runs the fuzzer on a schedule.
func FuzzNodeAction(f *testing.F) {
	for _, s := range []string{
		`{"action":"rename","display_name":"  Frankfurt 1  "}`, `{"action":"rename"}`, `{"action":"rename","display_name":"a\nb"}`,
		`{"action":"set_tags","tags":["B","a"," a ","x:y"]}`, `{"action":"set_tags","tags":["K"]}`, `{"action":"set_tags","tags":[]}`,
		`{"action":"quarantine","reason":""}`, `{"action":"revoke","reason":"Key leaked."}`, `{"action":"maintenance","enabled":true}`,
		`{"action":"set_location","latitude":50.1,"longitude":8.7,"country":" de ","city":"Frankfurt"}`,
		`{"action":"set_location","latitude":91,"longitude":0,"country":"DE"}`, `{"action":"set_role","role":"anchor"}`,
		`{"action":"set_ownership","ownership":"platform"}`, `{"action":"set_ownership","ownership":"enterprise"}`,
		`{"action":"diagnostic","measurement_type":"dns","target_id":"0193a2b4-0000-7000-8000-000000000000"}`, `{"action":"nope"}`,
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, body []byte) {
		var in NodeActionRequest
		if json.Unmarshal(body, &in) != nil {
			return
		}
		if in.normalize() != nil {
			return
		}
		if _, ok := nodeActions[in.Action]; !ok {
			t.Fatalf("action %q accepted", in.Action)
		}
		for _, s := range []string{in.Reason, in.City} {
			if s != strings.TrimSpace(s) || strings.ContainsAny(s, "\r\n\x00") || utf8.RuneCountInString(s) > 200 {
				t.Fatalf("text %q accepted", s)
			}
		}
		switch in.Action {
		case "rename":
			if in.DisplayName == nil || utf8.RuneCountInString(*in.DisplayName) > 80 || strings.ContainsAny(*in.DisplayName, "\r\n") {
				t.Fatalf("display name %v accepted", in.DisplayName)
			}
		case "set_tags":
			if len(in.Tags) > maxNodeTags || !sort.StringsAreSorted(in.Tags) {
				t.Fatalf("tags %q accepted", in.Tags)
			}
			for i, tag := range in.Tags {
				if tag == "" || len(tag) > 40 || tag != strings.ToLower(tag) || i > 0 && in.Tags[i-1] == tag {
					t.Fatalf("tags %q accepted", in.Tags)
				}
			}
		case "quarantine", "revoke":
			if in.Reason == "" {
				t.Fatalf("%s without a reason accepted", in.Action)
			}
		case "set_location":
			if in.Latitude == nil || in.Longitude == nil || *in.Latitude < -90 || *in.Latitude > 90 || *in.Longitude < -180 || *in.Longitude > 180 ||
				len(in.Country) != 2 || in.Country != strings.ToUpper(in.Country) {
				t.Fatalf("location %v %v %q accepted", in.Latitude, in.Longitude, in.Country)
			}
		case "set_role":
			if in.Role != "probe" && in.Role != "anchor" {
				t.Fatalf("role %q accepted", in.Role)
			}
		case "set_ownership":
			if in.Ownership != "platform" && in.Ownership != "community" {
				t.Fatalf("ownership %q accepted", in.Ownership)
			}
		}
		// The normalized request is a fixed point.
		again := in
		if in.Tags != nil {
			again.Tags = append([]string{}, in.Tags...)
		}
		if err := again.normalize(); err != nil || !reflect.DeepEqual(again, in) {
			t.Fatalf("normalize is not stable: %+v, again %+v (%v)", in, again, err)
		}
	})
}
