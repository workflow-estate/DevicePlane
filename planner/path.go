package planner

import (
	"container/heap"
	"fmt"

	"github.com/workflow-estate/DevicePlane/sdk"
)

// Prefer fewer host boots, then fewer device resets, then fewer updates.
// Equal costs use the first route discovered in input order.
type cost struct{ boots, resets, steps int }

func (c cost) less(other cost) bool {
	if c.boots != other.boots {
		return c.boots < other.boots
	}
	if c.resets != other.resets {
		return c.resets < other.resets
	}
	return c.steps < other.steps
}
func reboot(t sdk.Transition) bool {
	return t.Activation == "host-reboot" || t.Activation == "joint-reboot"
}

type node struct {
	pair sdk.Pair
	cost cost
	seq  int
}
type queue []node

func (q queue) Len() int { return len(q) }
func (q queue) Less(i, j int) bool {
	if q[i].cost == q[j].cost {
		return q[i].seq < q[j].seq
	}
	return q[i].cost.less(q[j].cost)
}
func (q queue) Swap(i, j int) { q[i], q[j] = q[j], q[i] }
func (q *queue) Push(x any)   { *q = append(*q, x.(node)) }
func (q *queue) Pop() any     { n := len(*q) - 1; x := (*q)[n]; *q = (*q)[:n]; return x }

// Route selects the least disruptive sequence of eligible transitions.
func Route(d Device) ([]sdk.Transition, error) {
	graph := make(map[sdk.Pair][]sdk.Transition)
	for i, t := range d.Transitions {
		if err := t.Validate(); err != nil {
			return nil, fmt.Errorf("transition %d: %w", i, err)
		}
		graph[t.From] = append(graph[t.From], t)
	}
	best := map[sdk.Pair]cost{d.From: {}}
	prev := map[sdk.Pair]sdk.Transition{}
	q := queue{{pair: d.From}}
	seq := 0
	for q.Len() > 0 {
		n := heap.Pop(&q).(node)
		if n.cost != best[n.pair] {
			continue
		}
		if n.pair == d.To {
			path := make([]sdk.Transition, n.cost.steps)
			for i := len(path) - 1; i >= 0; i-- {
				path[i] = prev[n.pair]
				n.pair = path[i].From
			}
			return path, nil
		}
		for _, t := range graph[n.pair] {
			c := n.cost
			c.steps++
			if reboot(t) {
				c.boots++
			}
			if t.Activation == "device-reset" {
				c.resets++
			}
			if known, ok := best[t.To]; ok && !c.less(known) {
				continue
			}
			best[t.To] = c
			prev[t.To] = t
			seq++
			heap.Push(&q, node{t.To, c, seq})
		}
	}
	return nil, fmt.Errorf("no approved path from %v to %v", d.From, d.To)
}
