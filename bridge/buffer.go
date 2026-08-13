package bridge

import (
	"sync"
	"time"
)

// packetKey identifies a logical Econet packet for dedup purposes. The Econet control byte
// (ctrl) is treated as the closest equivalent of a sequence number: a station's retry of the
// same logical transaction reuses these header fields but may carry different payload bytes,
// so payload is deliberately excluded from the key - a retry supersedes, not duplicates, the
// earlier attempt.
type packetKey struct {
	dstNet, dstStn, srcNet, srcStn, port, ctrl int
}

type bufferedPacket struct {
	key      packetKey
	data     []byte
	queuedAt time.Time
}

// packetWindow is a per-destination-network store holding at most one entry per packetKey.
// The same structure and insert/flush/expire/clear primitives serve two different roles
// depending on the caller's own up/down knowledge (RouterEngine already knows this via its
// routing table, so the window itself deliberately does not track a redundant "mode" flag):
//   - route down: the caller ignores insert's returned bool and just wants the
//     replace-and-requeue side effect - a retry evicts the stale held copy and becomes the
//     new most-recent entry, ready to be delivered by a later flush.
//   - route up: the caller uses insert's returned bool to decide whether to actually forward
//     (fresh key, or a key last seen more than ttl ago) or suppress (an exact retry seen
//     within the last ttl).
type packetWindow struct {
	mu    sync.Mutex
	ttl   time.Duration
	order []*bufferedPacket // oldest first
	byKey map[packetKey]*bufferedPacket
}

func newPacketWindow(ttl time.Duration) *packetWindow {
	return &packetWindow{ttl: ttl, byKey: make(map[packetKey]*bufferedPacket)}
}

// insert evicts any existing entry for key and appends a new entry (key, data, now) at the
// tail. It reports wasDuplicate=true only if the evicted entry was itself inserted within the
// last ttl; an entry older than that is treated as unrelated for suppression purposes, even
// though it is still structurally replaced.
func (w *packetWindow) insert(now time.Time, key packetKey, data []byte) (wasDuplicate bool) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if old, ok := w.byKey[key]; ok {
		w.removeLocked(old)
		wasDuplicate = now.Sub(old.queuedAt) <= w.ttl
	}
	pkt := &bufferedPacket{key: key, data: data, queuedAt: now}
	w.order = append(w.order, pkt)
	w.byKey[key] = pkt
	return wasDuplicate
}

func (w *packetWindow) removeLocked(pkt *bufferedPacket) {
	for i, p := range w.order {
		if p == pkt {
			w.order = append(w.order[:i], w.order[i+1:]...)
			break
		}
	}
	delete(w.byKey, pkt.key)
}

// clear discards all entries unconditionally, regardless of ttl. Called when a network's
// route goes down, so stale "recently forwarded" bookkeeping left over from the up-state
// dedup cache can't later be mistaken by flush for a genuinely-buffered packet.
func (w *packetWindow) clear() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.order = nil
	w.byKey = make(map[packetKey]*bufferedPacket)
}

// flush returns all non-expired entries in FIFO (oldest-first) order and empties the window.
// Entries older than ttl as of now are dropped, not returned - late delivery of a stale retry
// is pointless. Called when a network's route is (re)registered.
func (w *packetWindow) flush(now time.Time) []*bufferedPacket {
	w.mu.Lock()
	defer w.mu.Unlock()

	var out []*bufferedPacket
	for _, pkt := range w.order {
		if now.Sub(pkt.queuedAt) <= w.ttl {
			out = append(out, pkt)
		}
	}
	w.order = nil
	w.byKey = make(map[packetKey]*bufferedPacket)
	return out
}

// expire drops (without returning) entries older than ttl. Used by a periodic sweep so a
// network that never reconnects doesn't retain buffered packets indefinitely. Safe to call at
// any time; flush independently re-checks ttl regardless of sweep cadence.
func (w *packetWindow) expire(now time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()

	kept := w.order[:0]
	for _, pkt := range w.order {
		if now.Sub(pkt.queuedAt) <= w.ttl {
			kept = append(kept, pkt)
		} else {
			delete(w.byKey, pkt.key)
		}
	}
	w.order = kept
}
