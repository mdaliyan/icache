package icache

import (
	"sync"
)

type tags[T any] struct {
	rw    sync.RWMutex
	pairs map[uint64]entries[T]
}

func (t *tags[T]) purge() {
	t.rw.Lock()
	defer t.rw.Unlock()
	t.pairs = make(map[uint64]entries[T])
}

func (t *tags[T]) add(e *entry[T]) {
	t.rw.Lock()
	defer t.rw.Unlock()
	if e == nil || e.tags == nil {
		return
	}
	for _, tag := range e.tags {
		var _, ok = t.pairs[tag]
		if ok {
			t.pairs[tag][e.key] = e
			continue
		}
		tags := make(entries[T])
		tags[e.key] = e
		t.pairs[tag] = tags
	}
}

// removeEntry detaches e from every tag it is registered with. It only takes
// the tags write lock and never acquires an entry lock, so it is safe to call
// while the caller already holds e.rw (for example during expiry cleanup).
func (t *tags[T]) removeEntry(e *entry[T]) {
	t.rw.Lock()
	defer t.rw.Unlock()

	if e == nil {
		return
	}
	for _, tag := range e.tags {
		entries, ok := t.pairs[tag]
		if !ok {
			continue
		}
		delete(entries, e.key)
		if len(entries) == 0 {
			delete(t.pairs, tag)
		}
	}
}

func (t *tags[T]) getEntriesWithTags(tags ...uint64) entrySlice[T] {
	// Snapshot the entries under the tags lock and release it before taking
	// entry locks. Holding the tags read lock across entry locks would invert
	// the entry -> tags lock order used by removeEntry and could deadlock
	// against expiry cleanup.
	t.rw.RLock()
	candidates := make(entrySlice[T], 0)
	for _, tag := range tags {
		entries, ok := t.pairs[tag]
		if !ok {
			continue
		}
		for _, e := range entries {
			if e != nil {
				candidates = append(candidates, e)
			}
		}
	}
	t.rw.RUnlock()

	var results entrySlice[T]
	for _, e := range candidates {
		e.rw.RLock()
		if !e.deleted {
			results = append(results, e)
		}
		e.rw.RUnlock()
	}
	return results
}
