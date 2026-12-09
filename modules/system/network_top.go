package system

import (
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/MindaugasR/stacktop/pkg/module"
)

const maxTopRows = 25

// topConnSampler ranks open TCP connections by traffic. The byte counters come
// from the kernel's sock_diag (the data `ss -i` prints); rates are the change
// between two samples.
type topConnSampler struct {
	rt     module.Runtime
	view   *netView
	prev   map[connKey]module.ConnBytes
	prevAt time.Time
}

type topRow struct {
	iface          string
	inbound        bool
	c              module.ConnBytes
	rxRate, txRate float64
}

func (s *topConnSampler) sample(now time.Time) error {
	p := s.rt.Services.Proc()
	bs, err := p.TCPBytes()
	if err != nil {
		return err
	}
	conns, err := p.TCPConns() // for the listening ports, which tell the direction
	if err != nil {
		return err
	}
	addrs, _ := p.IfaceAddrs()
	owners, listeners := ifaceOwners(addrs), listenerPorts(conns)
	sel := s.view.selected()

	cur := make(map[connKey]module.ConnBytes, len(bs))
	have := false
	for _, b := range bs {
		cur[connKey{b.Local, b.Remote}] = b
		have = have || b.HaveBytes
	}
	if len(bs) > 0 && !have {
		return errors.New("this kernel does not report bytes per connection")
	}
	if s.prev != nil {
		dt := now.Sub(s.prevAt).Seconds()
		var rows []topRow
		for k, b := range cur {
			iface, in := classifyConn(b.Local, owners, listeners)
			if sel != "" && iface != sel {
				continue
			}
			r := topRow{iface: iface, inbound: in, c: b}
			if old, ok := s.prev[k]; ok {
				r.rxRate, r.txRate = rate(b.BytesRecv, old.BytesRecv, dt), rate(b.BytesSent, old.BytesSent, dt)
			}
			rows = append(rows, r)
		}
		sort.Slice(rows, func(i, j int) bool {
			ri, rj := rows[i].rxRate+rows[i].txRate, rows[j].rxRate+rows[j].txRate
			if ri != rj {
				return ri > rj
			}
			ti, tj := rows[i].c.BytesRecv+rows[i].c.BytesSent, rows[j].c.BytesRecv+rows[j].c.BytesSent
			if ti != tj {
				return ti > tj
			}
			return rows[i].c.Remote.String()+rows[i].c.Local.String() < rows[j].c.Remote.String()+rows[j].c.Local.String()
		})
		if len(rows) > maxTopRows {
			rows = rows[:maxTopRows]
		}
		td := module.TableData{Columns: []module.Column{
			{Title: "IFACE"}, {Title: "DIR"}, {Title: "LOCAL"}, {Title: "REMOTE"},
			{Title: "↓/s", Align: module.AlignRight}, {Title: "↑/s", Align: module.AlignRight},
			{Title: "RECEIVED", Align: module.AlignRight}, {Title: "SENT", Align: module.AlignRight},
		}}
		for _, r := range rows {
			dir := "↑ out"
			if r.inbound {
				dir = "↓ in"
			}
			td.Rows = append(td.Rows, []module.Cell{
				{Text: r.iface}, {Text: dir}, {Text: fmt.Sprintf(":%d", r.c.Local.Port())}, {Text: r.c.Remote.String()},
				{Text: module.FormatBytes(r.rxRate)}, {Text: module.FormatBytes(r.txRate)},
				{Text: module.FormatBytes(float64(r.c.BytesRecv))}, {Text: module.FormatBytes(float64(r.c.BytesSent))},
			})
		}
		s.rt.Emit.Emit(idNetTop, td)
	}
	s.prev, s.prevAt = cur, now
	return nil
}
