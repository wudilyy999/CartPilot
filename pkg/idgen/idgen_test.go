package idgen

import (
	"errors"
	"sync"
	"testing"
	"time"
)

type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time        { return c.t }
func (c *fakeClock) sleep(d time.Duration) { c.t = c.t.Add(d) }

func newFake(t *testing.T, machine int, at time.Time) (*Generator, *fakeClock) {
	t.Helper()
	g, err := New(machine)
	if err != nil {
		t.Fatal(err)
	}
	c := &fakeClock{t: at}
	g.now, g.sleep = c.now, c.sleep
	return g, c
}

func TestNextIsUniqueUnderConcurrency(t *testing.T) {
	g, err := New(7)
	if err != nil {
		t.Fatal(err)
	}
	const workers, per = 8, 5000
	ids := make(chan int64, workers*per)
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for range per {
				id, err := g.Next()
				if err != nil {
					t.Error(err)
					return
				}
				ids <- id
			}
		})
	}
	wg.Wait()
	close(ids)
	seen := make(map[int64]struct{}, workers*per)
	// 单个 goroutine 内的发号顺序由 TestSingleCallerMonotonic 覆盖，这里只校验并发下不重复。
	for id := range ids {
		if _, dup := seen[id]; dup {
			t.Fatalf("duplicate id %d", id)
		}
		seen[id] = struct{}{}
		if _, m, _ := Parts(id); m != 7 {
			t.Fatalf("machine = %d", m)
		}
	}
}

func TestSequenceOverflowWaitsForNextMillisecond(t *testing.T) {
	start := Epoch.Add(time.Hour)
	g, c := newFake(t, 1, start)
	var last int64
	for i := range maxSequence + 2 {
		id, err := g.Next()
		if err != nil {
			t.Fatal(err)
		}
		if id <= last {
			t.Fatalf("id %d not increasing at %d", id, i)
		}
		last = id
	}
	if !c.t.After(start) {
		t.Fatal("clock did not advance after sequence overflow")
	}
	at, _, seq := Parts(last)
	if !at.Equal(start.Add(time.Millisecond)) || seq != 0 {
		t.Fatalf("after overflow at=%v seq=%d", at, seq)
	}
}

func TestClockBackward(t *testing.T) {
	start := Epoch.Add(time.Hour)
	g, c := newFake(t, 1, start)
	first, _ := g.Next()

	c.t = start.Add(-3 * time.Millisecond)
	second, err := g.Next()
	if err != nil {
		t.Fatalf("small rollback should wait: %v", err)
	}
	if second <= first {
		t.Fatal("id not increasing after waiting out rollback")
	}

	c.t = start.Add(-time.Second)
	if _, err := g.Next(); !errors.Is(err, ErrClockBackward) {
		t.Fatalf("large rollback err = %v", err)
	}
}

func TestNewRejectsOutOfRangeMachine(t *testing.T) {
	for _, m := range []int{-1, MaxMachine + 1} {
		if _, err := New(m); err == nil {
			t.Fatalf("machine %d accepted", m)
		}
	}
}

func TestBizNoRoundTrip(t *testing.T) {
	at := time.Date(2026, 11, 13, 6, 32, 1, 123_000_000, time.UTC)
	g, _ := newFake(t, 7, at)
	id, _ := g.Next()
	for _, buyer := range []int64{0, 63, 64, 1855_0000_0000_0001} {
		no := BizNo('T', id, Gene(buyer))
		if len(no) != bizNoLen {
			t.Fatalf("len(%s) = %d", no, len(no))
		}
		if no[:18] != "T20261113063201123" {
			t.Fatalf("prefix of %s", no)
		}
		gene, err := ParseGene(no)
		if err != nil || gene != Gene(buyer) {
			t.Fatalf("ParseGene(%s) = %d, %v; want %d", no, gene, err, Gene(buyer))
		}
	}
}

func FuzzParseGene(f *testing.F) {
	f.Add("T202611130632011230007001207")
	f.Add("")
	f.Add("T20261313063201123000700120x")
	f.Fuzz(func(t *testing.T, no string) {
		gene, err := ParseGene(no)
		if err == nil && (gene < 0 || gene >= Shards) {
			t.Fatalf("gene %d out of range for %q", gene, no)
		}
	})
}

func TestSingleCallerMonotonic(t *testing.T) {
	g, _ := New(2)
	var last int64
	for range 20000 {
		id, err := g.Next()
		if err != nil {
			t.Fatal(err)
		}
		if id <= last {
			t.Fatalf("%d after %d", id, last)
		}
		last = id
	}
}

func TestLeaseLostStopsGenerator(t *testing.T) {
	lost := make(chan struct{})
	lease := &MachineLease{Machine: 5, Lost: lost}
	deadline := time.Now().Add(time.Hour)
	lease.deadline.Store(&deadline)
	g := FromLease(lease)
	if _, err := g.Next(); err != nil {
		t.Fatal(err)
	}
	close(lost)
	if _, err := g.Next(); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("err = %v", err)
	}
}

func TestLeaseLossDuringClockWaitDoesNotIssueID(t *testing.T) {
	lost := make(chan struct{})
	lease := &MachineLease{Machine: 5, Lost: lost}
	deadline := time.Now().Add(time.Hour)
	lease.deadline.Store(&deadline)
	g := FromLease(lease)
	now := Epoch.Add(time.Hour)
	g.lastMs = now.Sub(Epoch).Milliseconds()
	clock := now.Add(-time.Millisecond)
	g.now = func() time.Time { return clock }
	g.sleep = func(time.Duration) {
		clock = now
		close(lost)
	}
	if id, err := g.Next(); id != 0 || !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("等待期间丢失租约后不能继续发号：id=%d err=%v", id, err)
	}
}
