package outbox

import "time"

// Backoff returns min(base*2^(attempt-1) + jitter, max), where jitter is in [0, base)
// and computed as rnd()*base. attempt is the 1-based number of the attempt that just
// failed (values < 1 are treated as 1). A nil rnd means no jitter. Overflow saturates to max.
func Backoff(attempt int, base, max time.Duration, rnd func() float64) time.Duration {
	if base <= 0 {
		return 0
	}
	if attempt < 1 {
		attempt = 1
	}
	var jitter time.Duration
	if rnd != nil {
		f := rnd()
		if f < 0 {
			f = 0
		}
		if f >= 1 {
			f = 0.999999
		}
		jitter = time.Duration(f * float64(base))
	}
	exp := base
	for i := 1; i < attempt; i++ {
		if max > 0 && exp >= max {
			return max
		}
		if exp > (1<<62)/2 { // would overflow on doubling
			if max > 0 {
				return max
			}
			return exp
		}
		exp *= 2
	}
	d := exp + jitter
	if d < exp { // overflow
		d = exp
	}
	if max > 0 && d > max {
		return max
	}
	return d
}
