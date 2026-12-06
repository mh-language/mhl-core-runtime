// mhl-store-redis is an official `state`-kind mhl extension backed by Redis:
// durable key/value state for `mhl serve mcp --http` (sessions, `run/*`
// checkpoints, `run/*` locks). Drop-in for src/mhl-store-postgres — the same
// wire contract (get / put / delete / list over
// newline-delimited JSON-RPC on stdin/stdout).
//
// It implements the optional "cas" capability (advertised in the initialize
// handshake): put_if_absent (SET ... NX) and compare_and_swap (a Lua EVAL),
// single atomic operations the `mhl serve` cross-replica run lock is built on.
//
// Sibling: src/mhl-extensions/mhl-cache-redis is the `data`-kind Redis
// extension (TTL, incr, expire) — a different kind, installable alongside.
//
//	extension state S {
//	    url: env("REDIS_URL")   // redis://[user:pass@]host:port/db  (rediss:// = TLS)
//	    # or: addr / username / password / db / tls
//	}
//
// Methods: get(key) -> any|null · put(key, value) · delete(key) ·
// list(prefix) -> [string] · put_if_absent(key, value) -> bool ·
// compare_and_swap(key, expected, value) -> bool
//
// The runtime runs one sidecar for every declaration of this kind and sends
// each call the declaration's resolved properties. Each distinct
// configuration gets its own client (see conns), so two declarations never
// share a server, a db or a key prefix.
package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	extID      = "mhl.state.redis"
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
		Kind  string `json:"kind"`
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

func (p callParams) arg(name string, pos int) any {
	if v, ok := p.NamedArgs[name]; ok {
		return v
	}
	if pos >= 0 && pos < len(p.Args) {
		return p.Args[pos]
	}
	return nil
}

func (p callParams) strArg(name string, pos int) string {
	s, _ := p.arg(name, pos).(string)
	return s
}

// maxClients bounds the clients the sidecar keeps open, each with up to its
// declaration's pool_size connections. One per declaration is the normal
// case; past it the least recently used idle client is closed.
const maxClients = 16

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
				// "cas": atomic put_if_absent / compare_and_swap. The mhl serve
				// layer enables cross-replica run locking only for a store that
				// advertises it.
				"capabilities": []string{"cas"},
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
	stores *conns[*redisStore]
	logMu  sync.Mutex
	logs   map[string]*os.File
	calls  atomic.Int64
}

func newServer() *server {
	return &server{
		stores: newConns(maxClients, func(st *redisStore) { st.close() }),
		logs:   map[string]*os.File{},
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
	st, release, err := s.stores.acquire(cfg.key(), func() (*redisStore, error) {
		st, err := newRedisStore(context.Background(), cfg)
		s.logEvent(logPath, map[string]any{
			"ev": "init", "pid": os.Getpid(), "decl": p.Declaration.Name, "addr": redacted(cfg.Addr),
			"db": cfg.DB, "tls": cfg.TLS, "prefix": cfg.KeyPrefix, "err": errStr(err),
		})
		return st, err
	})
	if err != nil {
		return fail(err.Error())
	}
	defer release()

	ctx := context.Background()
	n := s.calls.Add(1)
	start := time.Now()
	key := p.strArg("key", 0)

	var res rpc
	switch p.Operation {
	case "get":
		raw, ok, err := st.get(ctx, key)
		switch {
		case err != nil:
			res = fail(err.Error())
		case !ok:
			res = rpc{ID: msg.ID, Result: nil}
		default:
			var v any
			if err := json.Unmarshal(raw, &v); err != nil {
				res = fail("corrupt value at " + key + ": " + err.Error())
			} else {
				res = rpc{ID: msg.ID, Result: v}
			}
		}

	case "put":
		b, err := json.Marshal(p.arg("value", 1))
		if err != nil {
			res = fail(err.Error())
			break
		}
		res = okOrFail(msg.ID, st.put(ctx, key, b), fail)

	case "delete":
		res = okOrFail(msg.ID, st.del(ctx, key), fail)

	case "list":
		keys, err := st.list(ctx, p.strArg("prefix", 0))
		if err != nil {
			res = fail(err.Error())
		} else {
			res = rpc{ID: msg.ID, Result: keys}
		}

	case "put_if_absent":
		b, err := json.Marshal(p.arg("value", 1))
		if err != nil {
			res = fail(err.Error())
			break
		}
		acquired, err := st.putIfAbsent(ctx, key, b)
		if err != nil {
			res = fail(err.Error())
		} else {
			res = rpc{ID: msg.ID, Result: acquired}
		}

	case "compare_and_swap":
		exp := jsonBytes(p.arg("expected", 1))
		b, err := json.Marshal(p.arg("value", 2))
		if err != nil {
			res = fail(err.Error())
			break
		}
		swapped, err := st.compareAndSwap(ctx, key, exp, b)
		if err != nil {
			res = fail(err.Error())
		} else {
			res = rpc{ID: msg.ID, Result: swapped}
		}

	default:
		res = fail("redis: unknown operation " + p.Operation)
	}

	s.logEvent(logPath, map[string]any{
		"ev": "call", "seq": n, "decl": p.Declaration.Name, "op": p.Operation,
		"key": key, "dur_us": time.Since(start).Microseconds(), "err": res.Error != nil,
	})
	return res
}

func okOrFail(id json.RawMessage, err error, fail func(string) rpc) rpc {
	if err != nil {
		return fail(err.Error())
	}
	return rpc{ID: id, Result: nil}
}

// jsonBytes returns the raw JSON text for a call argument. The mhl serve layer
// sends compare_and_swap's `expected` as a string holding the exact bytes a
// prior `get` returned; a `.mh` caller might pass a value directly, so
// anything else is marshalled.
func jsonBytes(v any) []byte {
	if s, ok := v.(string); ok {
		return []byte(s)
	}
	b, _ := json.Marshal(v)
	return b
}

// declConfig reads a call's declaration properties into the client
// configuration it needs, plus its wire-trace path ("" = none). It runs on
// every call: the properties are resolved per call and may differ.
func declConfig(p callParams) (storeConfig, string, error) {
	props := map[string]any{}
	for _, pr := range p.Declaration.Props {
		props[pr.Name] = pr.Value
	}
	gets := func(k string) string { v, _ := props[k].(string); return v }
	boolp := func(k string) bool { v, _ := props[k].(bool); return v }
	logPath := gets("log")

	cc := clientConfig{
		Addr:          gets("addr"),
		Username:      gets("username"),
		Password:      gets("password"),
		DB:            int(numArg(props["db"])),
		TLS:           boolp("tls"),
		TLSSkipVerify: boolp("tls_skip_verify"),
		PoolSize:      int(numArg(props["pool_size"])),
	}
	if u := gets("url"); u != "" {
		if err := applyURL(&cc, u); err != nil {
			return storeConfig{}, logPath, err
		}
	}
	for _, name := range []string{"dial_timeout", "read_timeout"} {
		v := gets(name)
		if v == "" {
			continue
		}
		d, err := time.ParseDuration(v)
		if err != nil {
			return storeConfig{}, logPath, fmt.Errorf("redis: bad `%s` %q: %v", name, v, err)
		}
		if name == "dial_timeout" {
			cc.DialTimeout = d
		} else {
			cc.ReadTimeout = d
		}
	}
	return storeConfig{clientConfig: cc, KeyPrefix: gets("key_prefix")}, logPath, nil
}

// key identifies the client cfg needs: two declarations share one only when
// every field is equal. Hashed so the credentials it covers are not kept in
// a second readable copy.
func (cfg storeConfig) key() string {
	b, _ := json.Marshal(cfg)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func (s *server) shutdown(via string) {
	s.stores.closeAll()
	s.logMu.Lock()
	paths := make([]string, 0, len(s.logs))
	for path := range s.logs {
		paths = append(paths, path)
	}
	s.logMu.Unlock()
	for _, path := range paths {
		s.logEvent(path, map[string]any{"ev": "shutdown", "calls": s.calls.Load(), "via": via})
	}
}

// logEvent appends m to the wire trace at path ("" = none), opening it once.
// Declarations may name different files.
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

// applyURL fills cc from redis://[user:pass@]host:port/db (rediss:// => TLS).
func applyURL(cc *clientConfig, raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("redis: bad `url` %q: %w", raw, err)
	}
	switch u.Scheme {
	case "redis":
	case "rediss":
		cc.TLS = true
	default:
		return fmt.Errorf("redis: `url` scheme must be redis:// or rediss://, got %q", u.Scheme)
	}
	if u.Host != "" {
		cc.Addr = u.Host
	}
	if u.User != nil {
		if name := u.User.Username(); name != "" {
			cc.Username = name
		}
		if pw, ok := u.User.Password(); ok {
			cc.Password = pw
		}
	}
	if p := strings.Trim(u.Path, "/"); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil {
			return fmt.Errorf("redis: `url` db segment %q is not a number", p)
		}
		cc.DB = n
	}
	return nil
}

func redacted(addr string) string {
	if i := strings.Index(addr, "@"); i >= 0 {
		return addr[i+1:]
	}
	return addr
}

func errStr(err error) any {
	if err == nil {
		return nil
	}
	return err.Error()
}

func numArg(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case int:
		return float64(n)
	case int64:
		return float64(n)
	case json.Number:
		f, _ := n.Float64()
		return f
	case string:
		f, _ := strconv.ParseFloat(n, 64)
		return f
	}
	return 0
}
