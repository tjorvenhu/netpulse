package stats

// Rolling is a fixed-size window over the most recent values.
type Rolling struct {
	buf  []float64
	next int
	n    int
}

// NewRolling returns a window that keeps the last size values. A size below
// 1 is treated as 1.
func NewRolling(size int) *Rolling {
	if size < 1 {
		size = 1
	}
	return &Rolling{buf: make([]float64, size)}
}

// Add appends a value and evicts the oldest one when the window is full.
func (r *Rolling) Add(x float64) {
	r.buf[r.next] = x
	r.next = (r.next + 1) % len(r.buf)
	if r.n < len(r.buf) {
		r.n++
	}
}

// Len returns the number of values in the window.
func (r *Rolling) Len() int { return r.n }

// Full reports whether the window holds size values.
func (r *Rolling) Full() bool { return r.n == len(r.buf) }

// Values returns a copy of the window, oldest first.
func (r *Rolling) Values() []float64 {
	out := make([]float64, 0, r.n)
	start := 0
	if r.n == len(r.buf) {
		start = r.next
	}
	for i := 0; i < r.n; i++ {
		out = append(out, r.buf[(start+i)%len(r.buf)])
	}
	return out
}

// Mean returns the mean of the window, NaN when it is empty.
func (r *Rolling) Mean() float64 { return Mean(r.Values()) }

// Median returns the median of the window, NaN when it is empty.
func (r *Rolling) Median() float64 { return Median(r.Values()) }

// Quantile returns the q-quantile of the window, NaN when it is empty.
func (r *Rolling) Quantile(q float64) float64 { return Quantile(r.Values(), q) }

// MAD returns the raw median absolute deviation of the window, NaN when it
// is empty.
func (r *Rolling) MAD() float64 { return MAD(r.Values()) }
