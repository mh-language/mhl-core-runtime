// mhl-cache-redis is an official `data`-kind mhl extension backed by Redis:
// TTL-first key/value caching for `.mh` workflows.
//
// Different kind from the `state` extensions, so it can be installed alongside them.
// It is a plain capability — `mhl serve mcp --http` does not route anything to
// it automatically.
//
//	extension data C {
//	    url:        env("REDIS_URL")        // redis://[user:pass@]host:port/db  (rediss:// = TLS)
//	    # or: addr / username / password / db / tls
//	    ttl:        "5m"                     // default expiry for set() without its own
//	    key_prefix: "app:"
//	}
//
//	pipeline P {
//	    step warm {
//	        var hit = C.get("user:42")
//	        if (hit == null) {
//	            C.set("user:42", { name: "Ana" }, "10m")
//	        }
//	    }
//	    step rate {
//	        var n = C.incr("calls:2026-08-31")   // atomic
//	    }
//	}
//
// Methods: get(key) -> any|null · set(key, value[, ttl]) · delete(key) ·
// has(key) -> bool · incr(key) -> int · incrBy(key, n) -> int ·
// expire(key, ttl) -> bool · ttl(key) -> int  (-1 no expiry, -2 missing).
// ttl is "30s"/"5m"/"1h" or a number of seconds.
//
// The runtime runs one sidecar for every declaration of this kind and sends
// each call the declaration's resolved properties. Each distinct
// configuration gets its own client (see conns), so two declarations never
// share a server, a db, a key prefix or a default TTL.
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
	extID      = "mhl.data.redis"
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

func (p callParams) has(name string, pos int) bool {
	if _, ok := p.NamedArgs[name]; ok {
		return true
	}
	return pos >= 0 && pos < len(p.Args)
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
	caches *conns[*redisCache]
	logMu  sync.Mutex
	logs   map[string]*os.File
	calls  atomic.Int64
}

func newServer() *server {
	return &server{
		caches: newConns(maxClients, func(c *redisCache) { c.close() }),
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
	cache, release, err := s.caches.acquire(cfg.key(), func() (*redisCache, error) {
		c, err := newRedisCache(context.Background(), cfg)
		s.logEvent(logPath, map[string]any{
			"ev": "init", "pid": os.Getpid(), "decl": p.Declaration.Name, "addr": redacted(cfg.Addr),
			"db": cfg.DB, "tls": cfg.TLS, "prefix": cfg.KeyPrefix,
			"default_ttl_ms": cfg.DefaultTTL.Milliseconds(), "err": errStr(err),
		})
		return c, err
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
		v, err := cache.get(ctx, key)
		res = valueOrFail(msg.ID, v, err, fail)
	case "set":
		err := cache.set(ctx, key, p.arg("value", 1), p.arg("ttl", 2), p.has("ttl", 2))
		res = okOrFail(msg.ID, err, fail)
	case "delete":
		res = okOrFail(msg.ID, cache.del(ctx, key), fail)
	case "has":
		v, err := cache.has(ctx, key)
		res = valueOrFail(msg.ID, v, err, fail)
	case "incr":
		v, err := cache.incr(ctx, key)
		res = valueOrFail(msg.ID, v, err, fail)
	case "incrBy":
		v, err := cache.incrBy(ctx, key, int64(numArg(p.arg("amount", 1))))
		res = valueOrFail(msg.ID, v, err, fail)
	case "expire":
		v, err := cache.expire(ctx, key, p.arg("ttl", 1))
		res = valueOrFail(msg.ID, v, err, fail)
	case "ttl":
		v, err := cache.ttl(ctx, key)
		res = valueOrFail(msg.ID, v, err, fail)
	default:
		res = fail("redis: unknown operation " + p.Operation)
	}

	s.logEvent(logPath, map[string]any{
		"ev": "call", "seq": n, "decl": p.Declaration.Name, "op": p.Operation,
		"key": key, "dur_us": time.Since(start).Microseconds(), "err": res.Error != nil,
	})
	return res
}

func valueOrFail(id json.RawMessage, v any, err error, fail func(string) rpc) rpc {
	if err != nil {
		return fail(err.Error())
	}
	return rpc{ID: id, Result: v}
}

func okOrFail(id json.RawMessage, err error, fail func(string) rpc) rpc {
	if err != nil {
		return fail(err.Error())
	}
	return rpc{ID: id, Result: nil}
}

// declConfig reads a call's declaration properties into the client
// configuration it needs, plus its wire-trace path ("" = none). It runs on
// every call: the properties are resolved per call and may differ.
func declConfig(p callParams) (cacheConfig, string, error) {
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
		DB:            int(numProp(props["db"])),
		TLS:           boolp("tls"),
		TLSSkipVerify: boolp("tls_skip_verify"),
		PoolSize:      int(numProp(props["pool_size"])),
	}
	if u := gets("url"); u != "" {
		if err := applyURL(&cc, u); err != nil {
			return cacheConfig{}, logPath, err
		}
	}
	for _, name := range []string{"dial_timeout", "read_timeout"} {
		v := gets(name)
		if v == "" {
			continue
		}
		d, err := time.ParseDuration(v)
		if err != nil {
			return cacheConfig{}, logPath, fmt.Errorf("redis: bad `%s` %q: %v", name, v, err)
		}
		if name == "dial_timeout" {
			cc.DialTimeout = d
		} else {
			cc.ReadTimeout = d
		}
	}

	var defTTL time.Duration
	if v := props["ttl"]; v != nil {
		d, err := parseTTL(v)
		if err != nil {
			return cacheConfig{}, logPath, err
		}
		defTTL = d
	}
	return cacheConfig{clientConfig: cc, KeyPrefix: gets("key_prefix"), DefaultTTL: defTTL}, logPath, nil
}

// key identifies the client cfg needs: two declarations share one only when
// every field is equal. Hashed so the credentials it covers are not kept in
// a second readable copy.
func (cfg cacheConfig) key() string {
	b, _ := json.Marshal(cfg)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func (s *server) shutdown(via string) {
	s.caches.closeAll()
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

func numProp(v any) float64 { return numArg(v) }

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
