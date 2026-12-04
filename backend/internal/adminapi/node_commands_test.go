package adminapi

import (
	"testing"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
)

func TestNodeCommands(t *testing.T) {
	e := newEnv(t, withWorld())
	id := e.world.Nodes[2].ID
	path := "/nodes/" + id.String() + "/commands"

	e.exec(`UPDATE nodes SET pending_commands = '[]' WHERE id = $1`, id)
	var empty []NodeCommand
	res := e.get(path)
	if res.status != 200 {
		t.Fatalf("empty queue: %d %s", res.status, res.raw)
	}
	res.data(t, &empty)
	if len(empty) != 0 {
		t.Fatalf("empty queue: got %v", empty)
	}

	for _, body := range []map[string]any{
		{"action": "pause", "reason": "Power work"},
		{"action": "refresh_plan"},
	} {
		if res := e.do("POST", "/nodes/"+id.String()+"/actions", auth.RoleOperator, body); res.status != 200 {
			t.Fatalf("%v: %d %s", body, res.status, res.raw)
		}
	}

	var queued []NodeCommand
	res = e.do("GET", path, auth.RoleAnalyst, nil)
	if res.status != 200 {
		t.Fatalf("queue: %d %s", res.status, res.raw)
	}
	res.data(t, &queued)
	if len(queued) != 2 || queued[0].Type != "pause" || queued[0].Reason != "Power work" || queued[1].Type != "refresh_plan" {
		t.Fatalf("queue: got %+v", queued)
	}
	for _, c := range queued {
		if _, err := uuid.Parse(c.ID); err != nil {
			t.Fatalf("command id %q: %v", c.ID, err)
		}
	}

	tests := []struct {
		name string
		path string
		want int
	}{
		{"unknown node", "/nodes/" + uuid.New().String() + "/commands", 404},
		{"not a uuid", "/nodes/nope/commands", 404},
	}
	for _, tc := range tests {
		if res := e.do("GET", tc.path, auth.RoleAnalyst, nil); res.status != tc.want {
			t.Errorf("%s: got %d, want %d", tc.name, res.status, tc.want)
		}
	}
}
