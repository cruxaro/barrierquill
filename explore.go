package barrierquill

import (
	"context"
	"errors"
)

// Point reports the number of legal durable sets visited at a crash prefix.
type Point struct {
	After    int  `json:"after"`
	States   int  `json:"states"`
	Complete bool `json:"complete"`
}

// Report contains the earliest counterexample in deterministic prefix and
// exclusion-first order. Complete indicates exhaustion of the search space.
type Report struct {
	Version        int       `json:"version"`
	Status         string    `json:"status"`
	Scenario       string    `json:"scenario"`
	Complete       bool      `json:"complete"`
	States         int       `json:"states"`
	Points         []Point   `json:"points"`
	Reason         string    `json:"reason,omitempty"`
	Counterexample *Recovery `json:"counterexample,omitempty"`
}

// Explore enumerates every dependency-closed durable event set at each
// configured prefix until the state budget or context is exhausted.
// A zero limit requests the default 10,000 state visits.
func (p *Plan) Explore(ctx context.Context, limit int) (Report, error) {
	if limit == 0 {
		limit = 10_000
	}
	if limit < 1 || limit > MaxStates {
		return Report{}, errors.New("state budget must be 1..100000")
	}
	result := Report{Version: 1, Status: "pass", Complete: true, Scenario: p.fingerprint, Points: []Point{}}
	for _, after := range p.points {
		crash := p.checkpoints[after]
		selected := make([]bool, crash.end)
		point := Point{After: after}
		var visit func(int) bool
		visit = func(index int) bool {
			if err := ctx.Err(); err != nil {
				result.Reason = err.Error()
				return false
			}
			if index == len(selected) {
				if result.States == limit {
					result.Reason = "state budget exhausted"
					return false
				}
				point.States++
				result.States++
				img := p.materialize(selected)
				violations := p.violations(after, img)
				if len(violations) != 0 && result.Counterexample == nil {
					recovery := p.recovery(after, selected, img, violations)
					result.Counterexample = &recovery
				}
				return true
			}
			selected[index] = false
			if !crash.forced[index] && !visit(index+1) {
				return false
			}
			for _, dep := range p.events[index].Requires {
				if !selected[dep-1] {
					return true
				}
			}
			selected[index] = true
			return visit(index + 1)
		}
		point.Complete = visit(0)
		result.Points = append(result.Points, point)
		if !point.Complete {
			result.Complete = false
			break
		}
	}
	switch {
	case result.Counterexample != nil:
		result.Status = "violation"
	case !result.Complete:
		result.Status = "incomplete"
	}
	return result, nil
}
