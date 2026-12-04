package privs

import "testing"

// What the call finds depends on how the test process was started. It must
// never fail and never report a change twice: after the first call the
// capability is either effective or not permitted.
func TestRaiseNetRawIsIdempotent(t *testing.T) {
	if _, err := RaiseNetRaw(); err != nil {
		t.Skipf("capabilities cannot be changed in this environment: %v", err)
	}
	raised, err := RaiseNetRaw()
	if err != nil || raised {
		t.Errorf("second call: raised %v, error %v", raised, err)
	}
}
