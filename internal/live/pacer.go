package live

import "time"

// pacer sets the capture rate: the full rate right after a change, an
// action or the person's input, then halving down to the floor while the
// screen stays still.
type pacer struct {
	min, max, cur float64
}

func newPacer(minFPS, maxFPS float64) *pacer {
	if maxFPS < minFPS {
		maxFPS = minFPS
	}
	return &pacer{min: minFPS, max: maxFPS, cur: maxFPS}
}

func (p *pacer) next(changed bool) time.Duration {
	if changed {
		p.cur = p.max
	} else {
		p.cur = max(p.min, p.cur/2)
	}
	return p.interval()
}

func (p *pacer) bump() { p.cur = p.max }

func (p *pacer) interval() time.Duration {
	return time.Duration(float64(time.Second) / p.cur)
}
