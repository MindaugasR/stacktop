package mongodb

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"
)

func urlEscape(s string) string { return url.QueryEscape(s) }

func parseFloat(s string) (float64, error) { return strconv.ParseFloat(s, 64) }

// metaKeys are fields the driver adds to every command; they say nothing about
// what the command does.
var metaKeys = map[string]bool{"lsid": true, "$clusterTime": true, "$db": true, "txnNumber": true, "$readPreference": true,
	"readConcern": true, "writeConcern": true, "$audit": true, "$client": true, "apiVersion": true, "$configTime": true, "$topologyTime": true,
	"maxTimeMS": true, "comment": true, "$queryOptions": true, "signature": true, "mayBypassWriteBlocking": true}

// shape renders a command with its structure and without its data: keys stay,
// values become ?. The first value (the collection of find, update, aggregate…)
// stays, it is a name, not data. With literals true the values stay as well.
func shape(cmd bson.D, literals bool) string { return shapeOf(cmd, literals, true) }

// shapeOf renders a document; only the top level of a command has a name first.
func shapeOf(cmd bson.D, literals, top bool) string {
	var b strings.Builder
	b.WriteByte('{')
	n := 0
	for i, e := range cmd {
		if metaKeys[e.Key] {
			continue
		}
		if n > 0 {
			b.WriteString(", ")
		}
		n++
		b.WriteString(e.Key)
		b.WriteString(": ")
		switch {
		case i == 0 && top:
			if s, ok := e.Value.(string); ok {
				b.WriteString(s)
				continue
			}
			fallthrough
		default:
			b.WriteString(value(e.Value, literals))
		}
	}
	b.WriteByte('}')
	return b.String()
}

func value(v any, literals bool) string {
	switch x := v.(type) {
	case bson.D:
		return shapeOf(x, literals, false)
	case bson.A:
		if len(x) == 0 {
			return "[]"
		}
		if literals {
			parts := make([]string, 0, len(x))
			for _, e := range x {
				parts = append(parts, value(e, true))
			}
			return "[" + strings.Join(parts, ", ") + "]"
		}
		// a pipeline is an array of stages: show each; a list of values is one ?
		if _, ok := x[0].(bson.D); ok {
			parts := make([]string, 0, len(x))
			for _, e := range x {
				parts = append(parts, value(e, false))
			}
			return "[" + strings.Join(parts, ", ") + "]"
		}
		return "[?]"
	case bson.M:
		d := bson.D{}
		for k, e := range x {
			d = append(d, bson.E{Key: k, Value: e})
		}
		return shapeOf(d, literals, false)
	case nil:
		return "null"
	}
	if literals {
		return fmt.Sprint(v)
	}
	return "?"
}
