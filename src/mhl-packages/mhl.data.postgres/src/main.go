// mhl-sql-postgres is an official `data`-kind mhl extension: it runs free-form
// data queries (DQL) against PostgreSQL from a `.mh` workflow and returns rows
// as JSON objects.
//
// It is NOT the `state` KV backend (see src/mhl-store-postgres). Different
// kind, so both can be installed at once.
//
//	extension data Db {
//	    dsn:               env("DATABASE_URL")   // or host/port/dbname/user/password
//	    read_only:         true                  // default — DQL only; PG rejects writes
//	    max_rows:          10000                 // guard against unbounded SELECTs
//	    statement_timeout: "10s"
//	    max_conns:         4
//	}
//
//	pipeline Enrich {
//	    step pull {
//	        var users = Db.query(
//	            "SELECT id, email, plan FROM users WHERE org = $1 AND active = $2",
//	            orgId, true)
//	        log(users)   // [{"id":1,"email":"...","plan":"pro"}, ...]
//	    }
//	}
//
// Methods: query(sql, ...args) -> [object] · queryRow -> object|null ·
// queryValue -> any · exec(sql, ...args) -> int (single statement) ·
// execScript(sql) -> int (multi-statement DDL/DML in one transaction). exec and
// execScript work only when read_only is false. The first arg is the SQL; the
// rest bind to $1, $2, … — a value is never interpolated into the SQL text.
//
// The runtime runs one sidecar for every declaration of this kind and sends
// each call the declaration's resolved properties. Each distinct connection
// configuration gets its own pool (see conns), so two declarations never
// share a database, a role or a read-only mode.
package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	extID      = "mhl.data.postgres"
	extVersion = "1.0.1"
	apiVersion = "1"
)

type rpc struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result any             `json:"result,omitempty"`
	Error  *rpcErr         `json:"error,omitempty"`
}

type rpcErr struct {
	Code    string `json:"code,omitempty"`
	Message string `json:"message"`
}

type callParams struct {
	Declaration struct {
		Name  string `json:"name"`
		Props []struct {
			Name  string `json:"name"`
			Value any    `json:"value"`
		} `json:"props"`
	} `json:"declaration"`
	Operation string         `json:"operation"`
	Args      []any          `json:"args"`
	NamedArgs map[string]any `json:"named_args"`
}

// sqlAndArgs pulls the SQL text and the bind parameters out of a call: the
// `.mh` path sends them positionally (sql first), and a `{sql, args}` named
// form is accepted too.
func (p callParams) sqlAndArgs() (string, []any, error) {
	if s, ok := p.NamedArgs["sql"].(string); ok {
		args, _ := p.NamedArgs["args"].([]any)
		return s, args, nil
	}
	if len(p.Args) == 0 {
		return "", nil, fmt.Errorf("missing SQL text (first argument)")
	}
	s, ok := p.Args[0].(string)
	if !ok {
		return "", nil, fmt.Errorf("first argument must be the SQL string")
	}
	return s, p.Args[1:], nil
}

// maxPools bounds the pools the sidecar keeps open, each up to its
// declaration's max_conns. One per declaration is the normal case; past it the
// least recently used idle pool is closed.
const maxPools = 16

func main() {
	s := newServer()

	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 0, 64*1024), 8<<20)

	var outMu sync.Mutex
	enc := json.NewEncoder(os.Stdout)
	send := func(m rpc) { outMu.Lock(); _ = enc.Encode(m); outMu.Unlock() }

	var wg sync.WaitGroup
	for in.Scan() {
		line := strings.TrimSpace(in.Text())
		if line == "" {
			continue
		}
		var msg rpc
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			continue
		}
		switch msg.Method {
		case "initialize":
			send(rpc{ID: msg.ID, Result: map[string]any{
				"api_version": apiVersion,
				"extension":   map[string]string{"id": extID, "version": extVersion},
			}})
		case "call":
			wg.Add(1)
			go func() {
				defer wg.Done()
				send(s.handleCall(msg))
			}()
		case "shutdown":
			wg.Wait()
			s.shutdown("notify")
			return
		}
	}
	wg.Wait()
	s.shutdown("eof")
}

type server struct {
	pools *conns[*sqlDB]
	logMu sync.Mutex
	logs  map[string]*os.File
	calls atomic.Int64
}

func newServer() *server {
	return &server{
		pools: newConns(maxPools, func(d *sqlDB) { d.close() }),
		logs:  map[string]*os.File{},
	}
}

func (s *server) handleCall(msg rpc) rpc {
	fail := func(m string) rpc { return rpc{ID: msg.ID, Error: &rpcErr{Message: m}} }

	var p callParams
	if err := json.Unmarshal(msg.Params, &p); err != nil {
		return fail("bad params: " + err.Error())
	}
	cfg, logPath, err := declConfig(p)
	if err != nil {
		s.logEvent(logPath, map[string]any{"ev": "init", "pid": os.Getpid(), "decl": p.Declaration.Name, "err": errStr(err)})
		return fail(err.Error())
	}
	db, release, err := s.pools.acquire(cfg.key(), func() (*sqlDB, error) {
		db, err := newSQLDB(context.Background(), cfg)
		s.logEvent(logPath, map[string]any{
			"ev": "init", "pid": os.Getpid(), "decl": p.Declaration.Name, "target": dsnTarget(cfg),
			"read_only": cfg.ReadOnly, "err": errStr(err),
		})
		return db, err
	})
	if err != nil {
		return fail(err.Error())
	}
	defer release()

	sqlText, args, err := p.sqlAndArgs()
	if err != nil {
		return fail("sql-postgres: " + err.Error())
	}

	ctx := context.Background()
	n := s.calls.Add(1)
	start := time.Now()

	var res rpc
	switch p.Operation {
	case "query":
		rows, err := db.query(ctx, sqlText, args)
		if err != nil {
			res = fail(err.Error())
		} else {
			res = rpc{ID: msg.ID, Result: rows}
		}
	case "queryRow":
		row, err := db.queryRow(ctx, sqlText, args)
		if err != nil {
			res = fail(err.Error())
		} else {
			res = rpc{ID: msg.ID, Result: row}
		}
	case "queryValue":
		v, err := db.queryValue(ctx, sqlText, args)
		if err != nil {
			res = fail(err.Error())
		} else {
			res = rpc{ID: msg.ID, Result: v}
		}
	case "exec":
		affected, err := db.exec(ctx, sqlText, args)
		if err != nil {
			res = fail(err.Error())
		} else {
			res = rpc{ID: msg.ID, Result: affected}
		}
	case "execScript":
		affected, err := db.execScript(ctx, sqlText)
		if err != nil {
			res = fail(err.Error())
		} else {
			res = rpc{ID: msg.ID, Result: affected}
		}
	default:
		res = fail("sql-postgres: unknown operation " + p.Operation)
	}

	s.logEvent(logPath, map[string]any{
		"ev": "call", "seq": n, "decl": p.Declaration.Name, "op": p.Operation,
		"sql_head": head(sqlText), "nargs": len(args),
		"dur_us": time.Since(start).Microseconds(), "err": res.Error != nil,
	})
	return res
}

// declConfig reads a call's declaration properties into the pool
// configuration it needs, plus its wire-trace path ("" = none). It runs on
// every call: the properties are resolved per call and may differ.
func declConfig(p callParams) (sqlConfig, string, error) {
	props := map[string]any{}
	for _, pr := range p.Declaration.Props {
		props[pr.Name] = pr.Value
	}
	gets := func(k string) string { v, _ := props[k].(string); return v }
	logPath := gets("log")

	readOnly := true
	if b, ok := props["read_only"].(bool); ok {
		readOnly = b
	}
	var stmtTimeout time.Duration
	if v := gets("statement_timeout"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return sqlConfig{}, logPath, fmt.Errorf("sql-postgres: bad `statement_timeout` %q: %v", v, err)
		}
		stmtTimeout = d
	}
	return sqlConfig{
		DSN:              gets("dsn"),
		Host:             gets("host"),
		Port:             portString(props["port"]),
		DBName:           gets("dbname"),
		User:             gets("user"),
		Password:         gets("password"),
		SSLMode:          gets("sslmode"),
		ReadOnly:         readOnly,
		MaxRows:          int(numProp(props["max_rows"])),
		MaxConns:         int32(numProp(props["max_conns"])),
		StatementTimeout: stmtTimeout,
	}, logPath, nil
}

// key identifies the pool cfg needs: two declarations share one only when
// every field is equal. Hashed so the credentials it covers are not kept in
// a second readable copy.
func (cfg sqlConfig) key() string {
	b, _ := json.Marshal(cfg)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func (s *server) shutdown(via string) {
	s.pools.closeAll()
	s.logMu.Lock()
	paths := make([]string, 0, len(s.logs))
	for p := range s.logs {
		paths = append(paths, p)
	}
	s.logMu.Unlock()
	for _, p := range paths {
		s.logEvent(p, map[string]any{"ev": "shutdown", "calls": s.calls.Load(), "via": via})
	}
}

// logEvent appends m to the wire trace at path ("" = none), opening it once.
func (s *server) logEvent(path string, m map[string]any) {
	if path == "" {
		return
	}
	s.logMu.Lock()
	defer s.logMu.Unlock()
	f, ok := s.logs[path]
	if !ok {
		var err error
		if f, err = os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err != nil {
			return
		}
		s.logs[path] = f
	}
	m["t"] = time.Now().UnixNano()
	b, _ := json.Marshal(m)
	_, _ = f.Write(append(b, '\n'))
}

func head(sql string) string {
	sql = strings.Join(strings.Fields(sql), " ")
	if len(sql) > 80 {
		return sql[:80]
	}
	return sql
}

func errStr(err error) any {
	if err == nil {
		return nil
	}
	return err.Error()
}

func numProp(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case int:
		return float64(n)
	case json.Number:
		f, _ := n.Float64()
		return f
	case string:
		var f float64
		_, _ = fmt.Sscanf(n, "%g", &f)
		return f
	}
	return 0
}

func portString(v any) string {
	switch n := v.(type) {
	case string:
		return n
	case float64:
		return strconv.Itoa(int(n))
	case json.Number:
		return n.String()
	}
	return ""
}
