package engine_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/agent/internal/testcontroller"
)

// publicHost makes every request name the public agent host, the way the
// controller of the server stack knows itself, while the connection goes to
// the address the agent was given (http://server:8081 in the stack).
type publicHost struct{ host string }

func (p publicHost) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Host = p.host
	return http.DefaultTransport.RoundTrip(r)
}

// TestControllerAudience: the built-in node of the server stack connects to
// an internal address and signs its enrollment proof for the public agent
// host. Without NETPULSE_CONTROLLER_AUDIENCE the proof names the internal
// address and the controller refuses it.
func TestControllerAudience(t *testing.T) {
	t.Parallel()
	const public = "agents.netpulse-agent-test.org"
	client := &http.Client{Transport: publicHost{host: public}, Timeout: 10 * time.Second}

	ctl := testcontroller.New()
	defer ctl.Close()
	startAgent(t, ctl, t.TempDir(), setup{http: client, flags: map[string]string{"CONTROLLER_AUDIENCE": "https://" + public}})
	node(t, ctl)

	refused := testcontroller.New()
	defer refused.Close()
	a := startAgent(t, refused, t.TempDir(), setup{http: client})
	waitFor(t, "a refused enrollment", func() bool { return strings.Contains(a.logs.String(), "bad_signature") })
	if ids := refused.NodeIDs(); len(ids) != 0 {
		t.Fatalf("enrolled with a proof for the internal address: %v", ids)
	}
}
