package main

import "sync"

// conns keeps one client per distinct declaration configuration. The runtime
// runs one sidecar per package for every declaration of its kind and sends
// each call the declaration's resolved properties, so the sidecar must not
// assume a single configuration: two declarations (or one whose properties
// are computed anew) get their own client.
//
// A client opens once per key, even when calls for it arrive concurrently;
// the others wait for that open. A failed open is not kept, so the next call
// tries again. Above max entries the least recently used idle client is
// closed to make room; a client in use is never closed.
type conns[T any] struct {
	mu      sync.Mutex
	entries map[string]*connEntry[T]
	max     int
	tick    int64
	closeFn func(T)
}

type connEntry[T any] struct {
	ready   chan struct{} // closed once open returned
	val     T
	err     error
	lastUse int64
	inUse   int
}

func newConns[T any](max int, closeFn func(T)) *conns[T] {
	return &conns[T]{entries: map[string]*connEntry[T]{}, max: max, closeFn: closeFn}
}

// acquire returns the client for key, opening it with open on first use. The
// caller must call release once done with the client; release is nil when err
// is not.
func (c *conns[T]) acquire(key string, open func() (T, error)) (val T, release func(), err error) {
	c.mu.Lock()
	c.tick++
	e, ok := c.entries[key]
	if ok {
		e.inUse++
		e.lastUse = c.tick
		c.mu.Unlock()
		<-e.ready
	} else {
		e = &connEntry[T]{ready: make(chan struct{}), inUse: 1, lastUse: c.tick}
		c.entries[key] = e
		victims := c.evictLocked()
		c.mu.Unlock()
		for _, v := range victims {
			c.closeFn(v)
		}
		e.val, e.err = open()
		if e.err != nil {
			c.mu.Lock()
			if c.entries[key] == e {
				delete(c.entries, key)
			}
			c.mu.Unlock()
		}
		close(e.ready)
	}
	release = func() {
		c.mu.Lock()
		e.inUse--
		c.mu.Unlock()
	}
	if e.err != nil {
		release()
		var zero T
		return zero, nil, e.err
	}
	return e.val, release, nil
}

// evictLocked removes the least recently used idle entries while there are
// more than max, returning their clients to close outside the lock. An idle
// entry (inUse 0) has always finished opening: its opener holds it until
// release.
func (c *conns[T]) evictLocked() []T {
	var victims []T
	for len(c.entries) > c.max {
		var lruKey string
		var lru *connEntry[T]
		for k, e := range c.entries {
			if e.inUse == 0 && (lru == nil || e.lastUse < lru.lastUse) {
				lruKey, lru = k, e
			}
		}
		if lru == nil {
			break // every client is in use: go over max rather than wait
		}
		delete(c.entries, lruKey)
		victims = append(victims, lru.val)
	}
	return victims
}

// closeAll closes every open client. Called once no call is in flight.
func (c *conns[T]) closeAll() {
	c.mu.Lock()
	var open []T
	for k, e := range c.entries {
		select {
		case <-e.ready:
			if e.err == nil {
				open = append(open, e.val)
			}
		default:
		}
		delete(c.entries, k)
	}
	c.mu.Unlock()
	for _, v := range open {
		c.closeFn(v)
	}
}

// size is the number of clients kept (open or opening).
func (c *conns[T]) size() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}
