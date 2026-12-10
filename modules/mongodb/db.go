package mongodb

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// db is what the module needs from a MongoDB server. The real one runs
// read-only commands; tests use a fake.
type db interface {
	// Info is buildInfo plus hello: version and role.
	Info(ctx context.Context) (info, error)
	// Status is serverStatus.
	Status(ctx context.Context) (status, error)
	// Ops lists the operations running now ($currentOp). Without the inprog
	// privilege only this session's own are visible: own is then true.
	Ops(ctx context.Context) (ops []op, own bool, err error)
	// Databases is listDatabases.
	Databases(ctx context.Context) ([]database, error)
	// Collections is the biggest collections of a database.
	Collections(ctx context.Context, dbname string, limit int) ([]collection, error)
	// Profile reads the latest entries of <db>.system.profile and the level.
	Profile(ctx context.Context, dbname string, limit int) ([]profileEntry, int, error)
	// Replication is replSetGetStatus; ErrNotReplica when this is a standalone.
	Replication(ctx context.Context) (replication, error)
	Close() error
}

// ErrNotReplica means the server does not run with a replica set.
var ErrNotReplica = errors.New("not running with a replica set")

type info struct {
	Version string
	Role    string // standalone, primary, secondary, arbiter, mongos, other
	SetName string
	MaxBSON int64
	Modules []string
	Storage string
}

type status struct {
	Uptime               float64
	ConnCurrent, ConnAvl float64
	Ops                  map[string]float64 // opcounters
	ResidentMB           float64
	NetIn, NetOut        float64
	CacheUsed, CacheMax  float64 // WiredTiger, bytes
	Dirty                float64
	Asserts              float64
	QueueTotal           float64 // operations waiting for a lock
	PageFaults           float64
	CursorsOpen          float64
	CursorsTimedOut      float64
	TTLDeleted           float64
	Repl                 string // "" when not replicated
	Raw                  bson.Raw
}

type op struct {
	ID       string
	Client   string
	User     string
	Type     string // query, update, command, getmore, ...
	NS       string
	Secs     float64
	Plan     string
	Waiting  bool
	Desc     string
	Command  bson.D
	Yields   int64
	Examined int64
	KeysExam int64
	Returned int64
	Progress string
	App      string
}

type database struct {
	Name  string
	Size  int64
	Empty bool
}

type collection struct {
	Name    string
	Count   int64
	Size    int64 // uncompressed data
	Storage int64 // on disk
	Index   int64
	Indexes int64
	AvgObj  int64
}

type profileEntry struct {
	Time     time.Time
	Op       string
	NS       string
	Millis   int64
	Plan     string
	Examined int64
	KeysExam int64
	Returned int64
	User     string
	Client   string
	Command  bson.D
}

type replMember struct {
	Name    string
	State   string
	Health  float64
	LagSecs float64 // behind the primary; -1 unknown
	Ping    float64
	Self    bool
	Uptime  float64
}

type replication struct {
	Set       string
	Members   []replMember
	OplogSecs float64 // time span the oplog covers; -1 unknown
}

// ---- the real thing ----

type mongoDB struct{ c *mongo.Client }

func openMongo(ctx context.Context, c conn) (db, error) {
	opts := options.Client().ApplyURI(c.URI).SetAppName("stacktop").
		SetServerSelectionTimeout(4 * time.Second).SetConnectTimeout(3 * time.Second).SetMaxPoolSize(2)
	if c.Direct {
		opts.SetDirect(true) // watch this very node, not whichever the set elects
	}
	cl, err := mongo.Connect(opts)
	if err != nil {
		return nil, err
	}
	pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := cl.Ping(pctx, nil); err != nil {
		_ = cl.Disconnect(context.Background())
		return nil, err
	}
	return &mongoDB{c: cl}, nil
}

func (m *mongoDB) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	return m.c.Disconnect(ctx)
}

func (m *mongoDB) cmd(ctx context.Context, dbname string, c bson.D) (bson.Raw, error) {
	return m.c.Database(dbname).RunCommand(ctx, c).Raw()
}

func (m *mongoDB) Info(ctx context.Context) (info, error) {
	var i info
	bi, err := m.cmd(ctx, "admin", bson.D{{Key: "buildInfo", Value: 1}})
	if err != nil {
		return i, err
	}
	i.Version = str(bi, "version")
	i.MaxBSON = int64(num(bi, "maxBsonObjectSize"))
	h, err := m.cmd(ctx, "admin", bson.D{{Key: "hello", Value: 1}})
	if err != nil {
		return i, err
	}
	i.SetName = str(h, "setName")
	switch {
	case str(h, "msg") == "isdbgrid":
		i.Role = "mongos"
	case flag(h, "isWritablePrimary") && i.SetName != "":
		i.Role = "primary"
	case flag(h, "secondary"):
		i.Role = "secondary"
	case flag(h, "arbiterOnly"):
		i.Role = "arbiter"
	case i.SetName == "":
		i.Role = "standalone"
	default:
		i.Role = "other"
	}
	return i, nil
}

func (m *mongoDB) Status(ctx context.Context) (status, error) {
	// serverStatus builds a large document; skip what we never read.
	raw, err := m.cmd(ctx, "admin", bson.D{{Key: "serverStatus", Value: 1}, {Key: "repl", Value: 0}, {Key: "metrics", Value: 1},
		{Key: "locks", Value: 0}, {Key: "tcmalloc", Value: 0}, {Key: "wiredTiger", Value: 1}})
	if err != nil {
		return status{}, err
	}
	s := status{
		Uptime: num(raw, "uptime"), ConnCurrent: num(raw, "connections", "current"), ConnAvl: num(raw, "connections", "available"),
		ResidentMB: num(raw, "mem", "resident"), NetIn: num(raw, "network", "bytesIn"), NetOut: num(raw, "network", "bytesOut"),
		CacheUsed: num(raw, "wiredTiger", "cache", "bytes currently in the cache"), CacheMax: num(raw, "wiredTiger", "cache", "maximum bytes configured"),
		Dirty: num(raw, "wiredTiger", "cache", "tracked dirty bytes in the cache"), Asserts: num(raw, "asserts", "regular") + num(raw, "asserts", "warning"),
		QueueTotal: num(raw, "globalLock", "currentQueue", "total"), PageFaults: num(raw, "extra_info", "page_faults"),
		CursorsOpen: num(raw, "metrics", "cursor", "open", "total"), CursorsTimedOut: num(raw, "metrics", "cursor", "timedOut"),
		Ops: map[string]float64{}, Raw: raw,
	}
	for _, k := range []string{"insert", "query", "update", "delete", "getmore", "command"} {
		s.Ops[k] = num(raw, "opcounters", k)
	}
	return s, nil
}

func (m *mongoDB) Ops(ctx context.Context) ([]op, bool, error) {
	run := func(all bool) ([]bson.Raw, error) {
		cur, err := m.c.Database("admin").Aggregate(ctx, bson.A{bson.D{{Key: "$currentOp", Value: bson.D{{Key: "allUsers", Value: all}, {Key: "idleConnections", Value: false}}}}})
		if err != nil {
			return nil, err
		}
		var raws []bson.Raw
		defer func() { _ = cur.Close(context.Background()) }()
		for cur.Next(ctx) {
			raws = append(raws, append(bson.Raw(nil), cur.Current...))
		}
		return raws, cur.Err()
	}
	own := false
	raws, err := run(true)
	if err != nil && isCode(err, 13) { // Unauthorized: no inprog privilege, look at our own session only
		own = true
		raws, err = run(false)
	}
	if err != nil {
		return nil, own, err
	}
	var out []op
	for _, r := range raws {
		o := op{ID: idString(r.Lookup("opid")), Client: str(r, "client"), Type: str(r, "op"), NS: str(r, "ns"), Secs: num(r, "secs_running"),
			Plan: str(r, "planSummary"), Waiting: flag(r, "waitingForLock"), Desc: str(r, "desc"), Yields: int64(num(r, "numYields")),
			Examined: int64(num(r, "docsExamined")), KeysExam: int64(num(r, "keysExamined")), Returned: int64(num(r, "nreturned")),
			Progress: str(r, "msg"), App: str(r, "appName")}
		if u := r.Lookup("effectiveUsers"); u.Type == bson.TypeArray {
			if vals, err := u.Array().Values(); err == nil && len(vals) > 0 {
				if d, ok := vals[0].DocumentOK(); ok {
					o.User = str(d, "user")
				}
			}
		}
		if c, ok := r.Lookup("command").DocumentOK(); ok {
			_ = bson.Unmarshal(c, &o.Command)
		}
		out = append(out, o)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Secs > out[j].Secs })
	return out, own, nil
}

func (m *mongoDB) Databases(ctx context.Context) ([]database, error) {
	raw, err := m.cmd(ctx, "admin", bson.D{{Key: "listDatabases", Value: 1}})
	if err != nil {
		return nil, err
	}
	var out []database
	if arr, ok := raw.Lookup("databases").ArrayOK(); ok {
		vals, _ := arr.Values()
		for _, v := range vals {
			if d, ok := v.DocumentOK(); ok {
				out = append(out, database{Name: str(d, "name"), Size: int64(num(d, "sizeOnDisk")), Empty: flag(d, "empty")})
			}
		}
	}
	return out, nil
}

func (m *mongoDB) Collections(ctx context.Context, dbname string, limit int) ([]collection, error) {
	d := m.c.Database(dbname)
	names, err := d.ListCollectionNames(ctx, bson.D{{Key: "type", Value: "collection"}})
	if err != nil {
		return nil, err
	}
	sort.Strings(names)
	if len(names) > 300 { // collStats per collection costs a round trip each
		names = names[:300]
	}
	var out []collection
	for _, n := range names {
		raw, err := m.cmd(ctx, dbname, bson.D{{Key: "collStats", Value: n}})
		if err != nil {
			continue // dropped meanwhile, or a view
		}
		out = append(out, collection{Name: n, Count: int64(num(raw, "count")), Size: int64(num(raw, "size")), Storage: int64(num(raw, "storageSize")),
			Index: int64(num(raw, "totalIndexSize")), Indexes: int64(num(raw, "nindexes")), AvgObj: int64(num(raw, "avgObjSize"))})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Storage+out[i].Index > out[j].Storage+out[j].Index })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *mongoDB) Profile(ctx context.Context, dbname string, limit int) ([]profileEntry, int, error) {
	lv, err := m.cmd(ctx, dbname, bson.D{{Key: "profile", Value: -1}}) // -1 only asks; it changes nothing
	if err != nil {
		return nil, 0, err
	}
	level := int(num(lv, "was"))
	cur, err := m.c.Database(dbname).Collection("system.profile").Find(ctx, bson.D{{Key: "ns", Value: bson.D{{Key: "$ne", Value: dbname + ".system.profile"}}}},
		options.Find().SetSort(bson.D{{Key: "ts", Value: -1}}).SetLimit(int64(limit)))
	if err != nil {
		return nil, level, err
	}
	defer func() { _ = cur.Close(context.Background()) }()
	var out []profileEntry
	for cur.Next(ctx) {
		r := cur.Current
		e := profileEntry{Time: r.Lookup("ts").Time(), Op: str(r, "op"), NS: str(r, "ns"), Millis: int64(num(r, "millis")), Plan: str(r, "planSummary"),
			Examined: int64(num(r, "docsExamined")), KeysExam: int64(num(r, "keysExamined")), Returned: int64(num(r, "nreturned")), User: str(r, "user"), Client: str(r, "client")}
		if c, ok := r.Lookup("command").DocumentOK(); ok {
			_ = bson.Unmarshal(c, &e.Command)
		}
		out = append(out, e)
	}
	return out, level, cur.Err()
}

func (m *mongoDB) Replication(ctx context.Context) (replication, error) {
	r := replication{OplogSecs: -1}
	raw, err := m.cmd(ctx, "admin", bson.D{{Key: "replSetGetStatus", Value: 1}})
	if err != nil {
		if isCode(err, 76) || isCode(err, 94) { // NoReplicationEnabled, NotYetInitialized
			return r, ErrNotReplica
		}
		return r, err
	}
	r.Set = str(raw, "set")
	var primary time.Time
	type mem struct {
		m replMember
		t time.Time
	}
	var ms []mem
	if arr, ok := raw.Lookup("members").ArrayOK(); ok {
		vals, _ := arr.Values()
		for _, v := range vals {
			d, ok := v.DocumentOK()
			if !ok {
				continue
			}
			x := mem{m: replMember{Name: str(d, "name"), State: str(d, "stateStr"), Health: num(d, "health"), Ping: num(d, "pingMs"), Self: flag(d, "self"), Uptime: num(d, "uptime"), LagSecs: -1}}
			if t, ok := d.Lookup("optimeDate").TimeOK(); ok {
				x.t = t
			}
			if x.m.State == "PRIMARY" {
				primary = x.t
			}
			ms = append(ms, x)
		}
	}
	for _, x := range ms {
		if x.m.State == "SECONDARY" && !primary.IsZero() && !x.t.IsZero() {
			x.m.LagSecs = primary.Sub(x.t).Seconds()
		}
		r.Members = append(r.Members, x.m)
	}
	// the oplog window: how far back a replica may fall behind and still catch up
	oplog := m.c.Database("local").Collection("oplog.rs")
	first, ferr := oplogTime(ctx, oplog, 1)
	last, lerr := oplogTime(ctx, oplog, -1)
	if ferr == nil && lerr == nil {
		r.OplogSecs = last.Sub(first).Seconds()
	}
	return r, nil
}

func oplogTime(ctx context.Context, c *mongo.Collection, dir int) (time.Time, error) {
	var raw bson.Raw
	err := c.FindOne(ctx, bson.D{}, options.FindOne().SetSort(bson.D{{Key: "$natural", Value: dir}}).SetProjection(bson.D{{Key: "ts", Value: 1}})).Decode(&raw)
	if err != nil {
		return time.Time{}, err
	}
	t, _, ok := raw.Lookup("ts").TimestampOK()
	if !ok {
		return time.Time{}, errors.New("no ts")
	}
	return time.Unix(int64(t), 0), nil
}

// ---- BSON helpers ----

func lookup(r bson.Raw, path ...string) bson.RawValue { return r.Lookup(path...) }

// num reads a number of any BSON numeric type, 0 when absent.
func num(r bson.Raw, path ...string) float64 {
	v := lookup(r, path...)
	switch v.Type {
	case bson.TypeInt32:
		return float64(v.Int32())
	case bson.TypeInt64:
		return float64(v.Int64())
	case bson.TypeDouble:
		return v.Double()
	case bson.TypeDecimal128:
		if f, err := parseFloat(v.Decimal128().String()); err == nil {
			return f
		}
	}
	return 0
}

func str(r bson.Raw, path ...string) string {
	if s, ok := lookup(r, path...).StringValueOK(); ok {
		return s
	}
	return ""
}

func flag(r bson.Raw, path ...string) bool {
	v := lookup(r, path...)
	if b, ok := v.BooleanOK(); ok {
		return b
	}
	return false
}

func idString(v bson.RawValue) string {
	switch v.Type {
	case bson.TypeInt32:
		return fmt.Sprint(v.Int32())
	case bson.TypeInt64:
		return fmt.Sprint(v.Int64())
	case bson.TypeString:
		return v.StringValue()
	}
	return ""
}

// ---- errors ----

// isCode reports whether err is a server error with this code.
func isCode(err error, code int32) bool {
	var ce mongo.CommandError
	if errors.As(err, &ce) {
		return ce.Code == code
	}
	return false
}

func errCode(err error) int32 {
	var ce mongo.CommandError
	if errors.As(err, &ce) {
		return ce.Code
	}
	return 0
}

func fmtErr(err error) string {
	if c := errCode(err); c != 0 {
		return fmt.Sprintf("%v (code %d)", err, c)
	}
	return err.Error()
}

// ---- connection ----

// conn describes how to reach the server.
type conn struct {
	URI     string
	Display string // the same without the password, for messages
	Direct  bool
}

var userinfo = regexp.MustCompile(`(://[^:/@]*):[^@/]*@`)

// hide takes the password out of a connection string.
func hide(uri string) string { return userinfo.ReplaceAllString(uri, "$1:…@") }

// buildConn makes a connection string from the pieces the config gave. A host
// without a URI means "this node": the driver is told not to discover the set.
func buildConn(host, port, user, password, authSource string, tls bool) conn {
	if host == "" {
		host = "127.0.0.1"
	}
	if port != "" && !strings.Contains(host, ":") {
		host += ":" + port
	} else if !strings.Contains(host, ":") && !strings.HasSuffix(host, ".sock") {
		host += ":27017"
	}
	if strings.HasPrefix(host, "/") { // a unix socket
		host = urlEscape(host)
	}
	auth := ""
	if user != "" {
		auth = urlEscape(user)
		if password != "" {
			auth += ":" + urlEscape(password)
		}
		auth += "@"
	}
	q := []string{}
	if authSource != "" {
		q = append(q, "authSource="+urlEscape(authSource))
	}
	if tls {
		q = append(q, "tls=true")
	}
	uri := "mongodb://" + auth + host + "/"
	if len(q) > 0 {
		uri += "?" + strings.Join(q, "&")
	}
	return conn{URI: uri, Display: hide(uri), Direct: true}
}
