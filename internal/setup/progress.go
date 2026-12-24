package setup

import "time"

const progressEvery = 250 * time.Millisecond

type progress struct {
	report      func(Event)
	step        string
	done, total int64
	last        time.Time
}

// progress reports the start of a step at once.
func (s *Setup) progress(step string, total int64) *progress {
	p := &progress{report: s.Report, step: step, total: total}
	p.send()
	return p
}

func (p *progress) send() {
	done, total := min(max(p.done, 0), p.total), p.total
	p.report(Event{Event: "progress", Step: p.step, Done: &done, Total: &total})
	p.last = time.Now()
}

func (p *progress) add(bytes int64) {
	p.done += bytes
	if p.done < 0 { // an earlier part was thrown away, so there is more to do
		p.total -= p.done
		p.done = 0
	}
	if time.Since(p.last) >= progressEvery {
		p.send()
	}
}

func (p *progress) finish() {
	if p.done != p.total || p.total == 0 {
		p.done = p.total
	}
	p.send()
}
