package bridge

import (
	"testing"
	"time"
)

func TestPacketWindowInsertFreshKeyForwards(t *testing.T) {
	w := newPacketWindow(10 * time.Second)
	now := time.Now()

	key := packetKey{dstNet: 2, dstStn: 128, srcNet: 1, srcStn: 10, port: 99, ctrl: 143}
	if dup := w.insert(now, key, []byte("first")); dup {
		t.Errorf("expected fresh key to report wasDuplicate=false, got true")
	}
}

func TestPacketWindowInsertDuplicateKeyReplacesData(t *testing.T) {
	w := newPacketWindow(10 * time.Second)
	now := time.Now()

	key := packetKey{dstNet: 2, dstStn: 128, srcNet: 1, srcStn: 10, port: 99, ctrl: 143}
	w.insert(now, key, []byte("first"))
	if dup := w.insert(now, key, []byte("second")); !dup {
		t.Errorf("expected duplicate key to report wasDuplicate=true, got false")
	}

	pkts := w.flush(now)
	if len(pkts) != 1 {
		t.Fatalf("expected exactly 1 entry after replace, got %d", len(pkts))
	}
	if string(pkts[0].data) != "second" {
		t.Errorf("expected replaced entry to carry the second payload, got %q", pkts[0].data)
	}
}

func TestPacketWindowDuplicateMovesToTail(t *testing.T) {
	w := newPacketWindow(10 * time.Second)
	now := time.Now()

	k1 := packetKey{dstNet: 2, dstStn: 1, port: 1, ctrl: 1}
	k2 := packetKey{dstNet: 2, dstStn: 2, port: 1, ctrl: 1}

	w.insert(now, k1, []byte("a"))
	w.insert(now, k2, []byte("b"))
	w.insert(now, k1, []byte("a2"))

	pkts := w.flush(now)
	if len(pkts) != 2 {
		t.Fatalf("expected 2 entries, got %d", len(pkts))
	}
	if pkts[0].key != k2 || pkts[1].key != k1 {
		t.Errorf("expected order [k2, k1] after k1's duplicate insert, got [%v, %v]", pkts[0].key, pkts[1].key)
	}
}

func TestPacketWindowDuplicateOutsideTTLIsNotSuppressed(t *testing.T) {
	ttl := 10 * time.Second
	w := newPacketWindow(ttl)
	t0 := time.Now()

	key := packetKey{dstNet: 2, dstStn: 128, port: 99, ctrl: 143}
	w.insert(t0, key, []byte("first"))

	if dup := w.insert(t0.Add(ttl+time.Millisecond), key, []byte("second")); dup {
		t.Errorf("expected duplicate insert outside the ttl window to report wasDuplicate=false, got true")
	}
}

func TestPacketWindowFlushDropsExpiredEntries(t *testing.T) {
	ttl := 10 * time.Second
	w := newPacketWindow(ttl)
	t0 := time.Now()

	w.insert(t0, packetKey{dstNet: 2, dstStn: 128, port: 99, ctrl: 143}, []byte("stale"))

	pkts := w.flush(t0.Add(ttl + time.Millisecond))
	if len(pkts) != 0 {
		t.Errorf("expected expired entry to be dropped by flush, got %d entries", len(pkts))
	}
}

func TestPacketWindowFlushKeepsEntriesWithinTTL(t *testing.T) {
	ttl := 10 * time.Second
	w := newPacketWindow(ttl)
	t0 := time.Now()

	w.insert(t0, packetKey{dstNet: 2, dstStn: 128, port: 99, ctrl: 143}, []byte("fresh"))

	pkts := w.flush(t0.Add(ttl - time.Millisecond))
	if len(pkts) != 1 {
		t.Fatalf("expected entry within ttl to be kept, got %d entries", len(pkts))
	}
}

func TestPacketWindowFlushEmptiesWindow(t *testing.T) {
	w := newPacketWindow(10 * time.Second)
	now := time.Now()

	w.insert(now, packetKey{dstNet: 2, dstStn: 128, port: 99, ctrl: 143}, []byte("x"))
	w.flush(now)

	if pkts := w.flush(now); len(pkts) != 0 {
		t.Errorf("expected second flush to return no entries, got %d", len(pkts))
	}
}

func TestPacketWindowExpireDropsOnlyStaleEntries(t *testing.T) {
	ttl := 10 * time.Second
	w := newPacketWindow(ttl)
	t0 := time.Now()

	staleKey := packetKey{dstNet: 2, dstStn: 1, port: 1, ctrl: 1}
	freshKey := packetKey{dstNet: 2, dstStn: 2, port: 1, ctrl: 1}

	w.insert(t0, staleKey, []byte("stale"))
	w.insert(t0.Add(ttl/2), freshKey, []byte("fresh"))

	// At t0+ttl+1ms, staleKey (inserted at t0) has expired but freshKey (inserted at
	// t0+ttl/2) has not.
	sweepAt := t0.Add(ttl + time.Millisecond)
	w.expire(sweepAt)

	pkts := w.flush(sweepAt)
	if len(pkts) != 1 {
		t.Fatalf("expected exactly 1 surviving entry after expire, got %d", len(pkts))
	}
	if pkts[0].key != freshKey {
		t.Errorf("expected the surviving entry to be the fresh one, got %v", pkts[0].key)
	}
}

func TestPacketWindowClearDiscardsEvenFreshEntries(t *testing.T) {
	w := newPacketWindow(10 * time.Second)
	now := time.Now()

	w.insert(now, packetKey{dstNet: 2, dstStn: 128, port: 99, ctrl: 143}, []byte("fresh"))
	w.clear()

	if pkts := w.flush(now); len(pkts) != 0 {
		t.Errorf("expected clear to discard entries regardless of ttl, got %d entries", len(pkts))
	}
}

func TestPacketWindowKeyExcludesPayloadButIncludesAllHeaderFields(t *testing.T) {
	base := packetKey{dstNet: 1, dstStn: 2, srcNet: 3, srcStn: 4, port: 5, ctrl: 6}

	variants := []packetKey{
		{dstNet: 99, dstStn: 2, srcNet: 3, srcStn: 4, port: 5, ctrl: 6},
		{dstNet: 1, dstStn: 99, srcNet: 3, srcStn: 4, port: 5, ctrl: 6},
		{dstNet: 1, dstStn: 2, srcNet: 99, srcStn: 4, port: 5, ctrl: 6},
		{dstNet: 1, dstStn: 2, srcNet: 3, srcStn: 99, port: 5, ctrl: 6},
		{dstNet: 1, dstStn: 2, srcNet: 3, srcStn: 4, port: 99, ctrl: 6},
		{dstNet: 1, dstStn: 2, srcNet: 3, srcStn: 4, port: 5, ctrl: 99},
	}

	w := newPacketWindow(10 * time.Second)
	now := time.Now()

	w.insert(now, base, []byte("base"))
	for _, v := range variants {
		w.insert(now, v, []byte("variant"))
	}

	pkts := w.flush(now)
	if len(pkts) != 1+len(variants) {
		t.Fatalf("expected each differing header field to produce a distinct key, got %d entries for %d inserts", len(pkts), 1+len(variants))
	}

	// Two inserts with an identical key but different payload must collide (key is header-only).
	w2 := newPacketWindow(10 * time.Second)
	w2.insert(now, base, []byte("payload-a"))
	dup := w2.insert(now, base, []byte("payload-b"))
	if !dup {
		t.Errorf("expected identical header fields with different payload to collide (dedupe key excludes payload)")
	}
	pkts2 := w2.flush(now)
	if len(pkts2) != 1 {
		t.Fatalf("expected exactly 1 entry when only payload differs, got %d", len(pkts2))
	}
}
