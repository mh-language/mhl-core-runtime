package main

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeClient struct {
	key    string
	closed atomic.Bool
}

func TestConnsOpensOncePerKeyUnderConcurrency(t *testing.T) {
	c := newConns(4, func(f *fakeClient) { f.closed.Store(true) })
	var opens atomic.Int32
	open := func(key string) func() (*fakeClient, error) {
		return func() (*fakeClient, error) {
			opens.Add(1)
			time.Sleep(20 * time.Millisecond) // a slow connect: others must wait, not open again
			return &fakeClient{key: key}, nil
		}
	}
	var wg sync.WaitGroup
	got := make([]*fakeClient, 20)
	for i := range got {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			key := []string{"a", "b"}[i%2]
			v, release, err := c.acquire(key, open(key))
			if err != nil {
				t.Error(err)
				return
			}
			defer release()
			got[i] = v
		}(i)
	}
	wg.Wait()
	if n := opens.Load(); n != 2 {
		t.Fatalf("opened %d clients for 2 keys", n)
	}
	for i, v := range got {
		if want := []string{"a", "b"}[i%2]; v == nil || v.key != want {
			t.Fatalf("call %d got %+v, want the %q client", i, v, want)
		}
	}
}

func TestConnsRetriesAFailedOpen(t *testing.T) {
	c := newConns(4, func(*fakeClient) {})
	boom := errors.New("connection refused")
	if _, _, err := c.acquire("k", func() (*fakeClient, error) { return nil, boom }); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if c.size() != 0 {
		t.Fatal("a failed open was kept")
	}
	v, release, err := c.acquire("k", func() (*fakeClient, error) { return &fakeClient{key: "k"}, nil })
	if err != nil || v.key != "k" {
		t.Fatalf("retry: %+v, %v", v, err)
	}
	release()
}

func TestConnsEvictsOnlyIdleClients(t *testing.T) {
	c := newConns(2, func(f *fakeClient) { f.closed.Store(true) })
	open := func(key string) func() (*fakeClient, error) {
		return func() (*fakeClient, error) { return &fakeClient{key: key}, nil }
	}
	a, relA, _ := c.acquire("a", open("a")) // held: must survive
	b, relB, _ := c.acquire("b", open("b"))
	relB()
	_, relC, _ := c.acquire("c", open("c")) // over max: b (idle) goes, a (in use) stays
	if !b.closed.Load() || a.closed.Load() {
		t.Fatalf("evicted the wrong client: a closed=%v, b closed=%v", a.closed.Load(), b.closed.Load())
	}
	// Everything in use: go over max rather than close a busy client.
	_, relD, _ := c.acquire("d", open("d"))
	if a.closed.Load() || c.size() != 3 {
		t.Fatalf("a closed=%v, size=%d", a.closed.Load(), c.size())
	}
	relA()
	relC()
	relD()

	c.closeAll()
	if !a.closed.Load() || c.size() != 0 {
		t.Fatal("closeAll left a client open")
	}
}
