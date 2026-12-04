package ping

import (
	"math"
	"sort"

	"github.com/tjorvenhu/netpulse/protocol"
)

func round3(v float64) float64 { return math.Round(v*1000) / 1000 }

// fillStats computes the statistics of a ping run. rtts holds one entry per
// probe that was sent, in sequence order, in milliseconds; a lost probe is
// -1. Jitter is the mean absolute difference of consecutive received RTTs
// (RFC 3550 style, without smoothing); a lost probe between two replies does
// not break the pair.
func fillStats(r *protocol.PingResult, rtts []float64) {
	r.Sent = len(rtts)
	r.RTTsMs = make([]float64, len(rtts))
	got := make([]float64, 0, len(rtts))
	for i, v := range rtts {
		if v < 0 {
			r.RTTsMs[i] = -1
			continue
		}
		r.RTTsMs[i] = round3(v)
		got = append(got, v)
	}
	r.Received = len(got)
	if r.Sent > 0 {
		r.LossPct = round3(float64(r.Sent-r.Received) / float64(r.Sent) * 100)
	}
	if len(got) == 0 {
		return
	}
	var sum, jitter float64
	lo, hi := got[0], got[0]
	for i, v := range got {
		sum += v
		lo, hi = math.Min(lo, v), math.Max(hi, v)
		if i > 0 {
			jitter += math.Abs(v - got[i-1])
		}
	}
	avg := sum / float64(len(got))
	var sq float64
	for _, v := range got {
		sq += (v - avg) * (v - avg)
	}
	sorted := append([]float64(nil), got...)
	sort.Float64s(sorted)
	median := sorted[len(sorted)/2]
	if len(sorted)%2 == 0 {
		median = (sorted[len(sorted)/2-1] + sorted[len(sorted)/2]) / 2
	}
	r.MinMs, r.MaxMs, r.AvgMs, r.MedianMs = round3(lo), round3(hi), round3(avg), round3(median)
	r.StddevMs = round3(math.Sqrt(sq / float64(len(got))))
	if len(got) > 1 {
		r.JitterMs = round3(jitter / float64(len(got)-1))
	}
}
