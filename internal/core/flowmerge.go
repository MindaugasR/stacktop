package core

import (
	"sort"

	"github.com/MindaugasR/stacktop/pkg/module"
)

// MergeFlows joins the parts of the map that modules reported. Nodes with the
// same ID become one: the first non-empty label, unit and note win, the highest
// severity wins, and of several rates the largest is kept (two modules that see
// the same traffic would otherwise count it twice). Links are joined the same
// way by (from, to). The result is ordered by ID, so a map does not jump around
// when modules report in a different order.
func MergeFlows(parts ...module.FlowData) module.FlowData {
	nodes := map[string]*module.FlowNode{}
	links := map[[2]string]*module.FlowLink{}
	for _, p := range parts {
		for _, n := range p.Nodes {
			if n.ID == "" {
				continue
			}
			cur, ok := nodes[n.ID]
			if !ok {
				c := n
				c.Outcomes = append([]module.FlowPart(nil), n.Outcomes...)
				nodes[n.ID] = &c
				continue
			}
			if cur.Label == "" {
				cur.Label = n.Label
			}
			if cur.Unit == "" || n.Rate > cur.Rate {
				if n.Unit != "" {
					cur.Unit = n.Unit
				}
			}
			cur.Rate = max(cur.Rate, n.Rate)
			if cur.Note == "" {
				cur.Note = n.Note
			}
			if len(n.Outcomes) > len(cur.Outcomes) {
				cur.Outcomes = append([]module.FlowPart(nil), n.Outcomes...)
			}
			cur.Severity = max(cur.Severity, n.Severity)
		}
		for _, l := range p.Links {
			if l.From == "" || l.To == "" || l.From == l.To {
				continue
			}
			k := [2]string{l.From, l.To}
			cur, ok := links[k]
			if !ok {
				c := l
				links[k] = &c
				continue
			}
			cur.Rate = max(cur.Rate, l.Rate)
			if cur.Unit == "" {
				cur.Unit = l.Unit
			}
			cur.Severity = max(cur.Severity, l.Severity)
		}
	}
	var out module.FlowData
	for _, n := range nodes {
		out.Nodes = append(out.Nodes, *n)
	}
	sort.Slice(out.Nodes, func(i, j int) bool { return out.Nodes[i].ID < out.Nodes[j].ID })
	for _, l := range links {
		// a link to a service nobody reported still needs a box
		for _, id := range []string{l.From, l.To} {
			if _, ok := nodes[id]; !ok {
				nodes[id] = &module.FlowNode{ID: id, Rate: -1}
				out.Nodes = append(out.Nodes, *nodes[id])
			}
		}
		out.Links = append(out.Links, *l)
	}
	sort.Slice(out.Links, func(i, j int) bool {
		if out.Links[i].From != out.Links[j].From {
			return out.Links[i].From < out.Links[j].From
		}
		return out.Links[i].To < out.Links[j].To
	})
	return out
}
