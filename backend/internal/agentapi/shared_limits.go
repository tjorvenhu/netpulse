package agentapi

import (
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
)

// sharedLimiter returns Deps.Limiter when it counts in a store shared by
// several API processes, and nil otherwise: then the limits stay in memory.
func (a *API) sharedLimiter() *httpx.Limiter {
	if l := a.d.Limiter; l != nil && l.Shared() {
		return l
	}
	return nil
}

// allowEnrollRequest limits enrollment requests per source address.
func (a *API) allowEnrollRequest(ip string, perMin int, now time.Time) (bool, time.Duration) {
	if l := a.sharedLimiter(); l != nil {
		d := l.Allow("agent.enroll.ip|"+ip, perMin, time.Minute)
		return d.Allowed, d.Reset
	}
	return a.enrollIP.allowN(ip, float64(perMin)/60, perMin, 1, now)
}

// takeNewNode counts a public enrollment against every limit, or against none
// when one is reached. In the shared store the check and the count are two
// steps, so concurrent requests can pass a limit by the number of processes,
// and a count is not given back when the enrollment fails afterwards.
func (a *API) takeNewNode(now time.Time, limits []windowLimit) (ok bool, retryAfter time.Duration, refundable bool) {
	l := a.sharedLimiter()
	if l == nil {
		ok, retryAfter = a.enrollWindow.take(now, limits...)
		return ok, retryAfter, true
	}
	for _, w := range limits {
		if d := l.Peek("agent.enroll.new|"+w.key, w.limit, time.Hour); d.Remaining < 1 {
			return false, d.Reset, false
		}
	}
	for _, w := range limits {
		if d := l.Allow("agent.enroll.new|"+w.key, w.limit, time.Hour); !d.Allowed {
			return false, d.Reset, false
		}
	}
	return true, 0, false
}

// allowResults limits the results of one node. The shared store counts in
// fixed windows of resultBurstMinutes holding burst results, which keeps the
// average rate and the burst of the token bucket used in memory.
func (a *API) allowResults(node string, perSec float64, burst, n int, now time.Time) (bool, time.Duration) {
	if l := a.sharedLimiter(); l != nil {
		d := l.AllowN("agent.results|"+node, n, burst, resultBurstMinutes*time.Minute)
		return d.Allowed, d.Reset
	}
	return a.resultRate.allowN(node, perSec, burst, n, now)
}
