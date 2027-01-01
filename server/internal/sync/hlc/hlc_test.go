package hlc

import (
	"sort"
	"sync"
	"testing"
	"time"
)

type fakeTime struct{ ms int64 }

func (f *fakeTime) now() time.Time              { return time.UnixMilli(f.ms) }
func (f *fakeTime) sleep(d time.Duration)       { f.ms += d.Milliseconds() }
func (f *fakeTime) clock(last Timestamp) *Clock { return NewWithSource(last, f.now, f.sleep) }

func TestClaimedTime(t *testing.T) {
	last := time.Date(9999, 12, 31, 23, 59, 59, int(999*time.Millisecond), time.UTC)
	at := uint64(last.UnixMilli())
	if got := ClaimedTime(Timestamp{MS: at, Counter: maxCounter}.String()); got == nil || !got.Equal(last) {
		t.Errorf("end of 9999 = %v", got)
	}
	if got := ClaimedTime(Timestamp{}.String()); got == nil || got.UnixMilli() != 0 {
		t.Errorf("zero = %v", got)
	}
	for _, s := range []string{Timestamp{MS: at + 1}.String(), Timestamp{MS: maxMS}.String(), "yesterday"} {
		if got := ClaimedTime(s); got != nil {
			t.Errorf("ClaimedTime(%s) = %v", s, got)
		}
	}
}

func TestEncoding(t *testing.T) {
	ts := Timestamp{MS: 0x19a1b2c, Counter: 3}
	if got := ts.String(); got != "0000019a1b2c-0003" {
		t.Errorf("String = %q", got)
	}
	back, err := Parse("0000019a1b2c-0003")
	if err != nil || back != ts {
		t.Errorf("Parse = %v, %v", back, err)
	}
	for _, bad := range []string{"", "0000019a1b2c0003", "0000019A1B2C-0003", "019a1b2c-0003", "0000019a1b2c-00003", "0000019a1b2c-000g"} {
		if _, err := Parse(bad); err == nil {
			t.Errorf("Parse(%q) accepted", bad)
		}
	}
	if (Timestamp{}).String() != "000000000000-0000" {
		t.Errorf("zero = %q", Timestamp{}.String())
	}
}

func TestStringOrderEqualsTimeOrder(t *testing.T) {
	stamps := []Timestamp{{MS: 2, Counter: 0}, {MS: 1, Counter: 0xffff}, {MS: 0xabc, Counter: 1}, {MS: 1, Counter: 2}, {MS: 0xabc, Counter: 0}}
	byString := append([]Timestamp(nil), stamps...)
	sort.Slice(byString, func(i, j int) bool { return byString[i].String() < byString[j].String() })
	byTime := append([]Timestamp(nil), stamps...)
	sort.Slice(byTime, func(i, j int) bool { return byTime[i].Compare(byTime[j]) < 0 })
	for i := range stamps {
		if byString[i] != byTime[i] {
			t.Fatalf("orders differ: %v vs %v", byString, byTime)
		}
	}
}

func TestLessUsesDeviceAsTieBreaker(t *testing.T) {
	a := Timestamp{MS: 5, Counter: 1}
	if !Less(a, "z", Timestamp{MS: 5, Counter: 2}, "a") {
		t.Error("smaller hlc must win regardless of device")
	}
	if !Less(a, "a", a, "b") || Less(a, "b", a, "a") || Less(a, "a", a, "a") {
		t.Error("equal hlc must be ordered by device id")
	}
}

func TestLocalTicks(t *testing.T) {
	f := &fakeTime{ms: 1000}
	c := f.clock(Timestamp{})

	if got := c.Now(); got != (Timestamp{MS: 1000}) {
		t.Errorf("first tick = %v", got)
	}
	if got := c.Now(); got != (Timestamp{MS: 1000, Counter: 1}) {
		t.Errorf("same ms = %v", got)
	}
	f.ms = 1001
	if got := c.Now(); got != (Timestamp{MS: 1001}) {
		t.Errorf("next ms = %v", got)
	}
	// Wall clock going backwards does not move the HLC back.
	f.ms = 500
	if got := c.Now(); got != (Timestamp{MS: 1001, Counter: 1}) {
		t.Errorf("after clock step back = %v", got)
	}
}

// A full counter raises the millisecond; the clock does not wait for the wall
// clock to get there, which could take up to MaxDrift (issue #968).
func TestCounterOverflowRaisesMillisecond(t *testing.T) {
	const wall = 1_000_000
	limit := uint64(wall + MaxDrift.Milliseconds())
	for _, ahead := range []uint64{wall, wall + 1, limit} {
		f := &fakeTime{ms: wall}
		c := f.clock(Timestamp{})
		if !c.Observe(Timestamp{MS: ahead, Counter: maxCounter}) {
			t.Fatalf("%d within the drift not followed", ahead)
		}
		if got := c.Now(); got != (Timestamp{MS: ahead + 1}) {
			t.Errorf("after overflow at %d = %v", ahead, got)
		}
		if got := c.Now(); got != (Timestamp{MS: ahead + 1, Counter: 1}) {
			t.Errorf("second tick after overflow at %d = %v", ahead, got)
		}
		if f.ms != wall {
			t.Errorf("clock waited %d ms at %d", f.ms-wall, ahead)
		}
	}
}

// Values rise strictly over several overflows with the wall clock standing
// still, also if the clock is set up again from its stored form each time
// around the overflow, as after a restart.
func TestStrictlyIncreasingOverOverflowAndRestart(t *testing.T) {
	f := &fakeTime{ms: 1000}
	c := f.clock(Timestamp{MS: 5000, Counter: maxCounter - 2})
	prev := c.Last()
	for i := range 3*(maxCounter+1) + 10 {
		if prev.Counter >= maxCounter-1 || prev.Counter <= 1 {
			stored, err := Parse(prev.String())
			if err != nil {
				t.Fatal(err)
			}
			c = f.clock(stored)
		}
		got := c.Now()
		if got.Compare(prev) <= 0 || got.String() <= prev.String() {
			t.Fatalf("tick %d: %v after %v", i, got, prev)
		}
		prev = got
	}
	if prev.MS != 5004 || f.ms != 1000 {
		t.Errorf("ended at %v, wall clock %d", prev, f.ms)
	}
	// Once the wall clock is ahead again, the clock follows it.
	f.ms = 5005
	if got := c.Now(); got != (Timestamp{MS: 5005}) {
		t.Errorf("wall clock ahead again = %v", got)
	}
}

// Concurrent callers never get the same value, also over an overflow.
func TestConcurrentTicksOverOverflow(t *testing.T) {
	const callers, ticks = 8, 200
	f := &fakeTime{ms: 1000}
	c := f.clock(Timestamp{MS: 5000, Counter: maxCounter - callers*ticks/2})
	got := make([][]Timestamp, callers)
	var wg sync.WaitGroup
	for i := range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range ticks {
				got[i] = append(got[i], c.Now())
			}
		}()
	}
	wg.Wait()
	seen := map[Timestamp]bool{}
	for _, own := range got {
		for i, ts := range own {
			if seen[ts] {
				t.Fatalf("%v handed out twice", ts)
			}
			seen[ts] = true
			if i > 0 && ts.Compare(own[i-1]) <= 0 {
				t.Fatalf("%v after %v", ts, own[i-1])
			}
		}
	}
	if c.Last().MS != 5001 {
		t.Errorf("no overflow: last = %v", c.Last())
	}
}

// Another device cannot push the clock past MaxDrift step by step: each value
// it sends is measured against the wall clock, not against the raised clock.
// Only the overflow itself leads beyond, by one millisecond.
func TestOverflowDoesNotAddUpBeyondDrift(t *testing.T) {
	f := &fakeTime{ms: 1_000_000}
	a, b := f.clock(Timestamp{}), f.clock(Timestamp{})
	for range 100 {
		limit := uint64(f.ms + MaxDrift.Milliseconds())
		// Several rounds in the same millisecond: the limit, and then always a
		// full counter on what the devices themselves have reached.
		for range 5 {
			a.Observe(Timestamp{MS: limit, Counter: maxCounter})
			b.Observe(Timestamp{MS: limit, Counter: maxCounter})
			b.Observe(a.Now())
			a.Observe(b.Now())
			for _, c := range []*Clock{a, b} {
				if last := c.Last(); last.MS != limit+1 {
					t.Fatalf("clock at %v, want 1 ms beyond the limit %d", last, limit)
				}
				if c.Observe(Timestamp{MS: limit + 1, Counter: maxCounter}) {
					t.Fatal("followed a value beyond the limit")
				}
			}
		}
		f.ms++
	}
}

func TestObserve(t *testing.T) {
	f := &fakeTime{ms: 10_000}
	c := f.clock(Timestamp{MS: 10_000})

	if !c.Observe(Timestamp{MS: 20_000, Counter: 7}) {
		t.Error("timestamp within drift rejected")
	}
	if got := c.Now(); got != (Timestamp{MS: 20_000, Counter: 8}) {
		t.Errorf("after observe = %v", got)
	}

	// Older timestamps do not move the clock back.
	c.Observe(Timestamp{MS: 1})
	if c.Last() != (Timestamp{MS: 20_000, Counter: 8}) {
		t.Errorf("observing older moved clock: %v", c.Last())
	}

	// Beyond MaxDrift the clock does not follow.
	far := Timestamp{MS: uint64(f.ms) + uint64(MaxDrift.Milliseconds()) + 1}
	if c.Observe(far) {
		t.Error("timestamp beyond drift accepted")
	}
	if c.Last().Compare(far) >= 0 {
		t.Error("clock followed a timestamp beyond MaxDrift")
	}
}

func TestRestore(t *testing.T) {
	f := &fakeTime{ms: 5}
	c := f.clock(Timestamp{})
	c.Restore(Timestamp{MS: 100, Counter: 2})
	if got := c.Now(); got != (Timestamp{MS: 100, Counter: 3}) {
		t.Errorf("after restore = %v", got)
	}
	c.Restore(Timestamp{MS: 1})
	if c.Last() != (Timestamp{MS: 100, Counter: 3}) {
		t.Errorf("restore moved clock back: %v", c.Last())
	}
}
