package icache

import (
	"testing"
	"time"
)

type item struct {
	ID string
}

func newItem(id string) item {
	return item{
		ID: id,
	}
}

var (
	item1 = newItem("1")
	item2 = newItem("2")
	item3 = newItem("3")
)

func TestNewCache(t *testing.T) {
	p := NewPot[item]()
	p.Set(item1.ID, item1)

	i1, err := p.Get(item1.ID)
	assertNoError(t, err, "Item1 must exist")
	assertEqual(t, item1, i1)
}

func TestClose(t *testing.T) {
	t.Run("pot without ttl", func(t *testing.T) {
		p := new(pot[int])
		p.init()
		time.Sleep(time.Millisecond * 10)

		assertNotNil(t, p.closed)
		err := p.Close()
		assertEqual(t, err, ErrNotClosable, "close() should throw error")
	})

	t.Run("pot with ttl", func(t *testing.T) {
		p := new(pot[int])
		WithTTL(time.Second)(p)
		p.init()
		time.Sleep(time.Millisecond * 10)

		err := p.Close()
		time.Sleep(time.Millisecond * 10)
		assertIsNil(t, err, "close() should not throw error")
	})
}

func TestDrop(t *testing.T) {

	t.Run("by key", func(t *testing.T) {
		p := NewPot[item]()
		p.Set(item1.ID, item1)
		assertEqual(t, 1, p.Len())
		p.Set(item2.ID, item2)
		p.Set(item3.ID, item3)
		assertEqual(t, 3, p.Len())
		p.Drop(item1.ID)
		assertEqual(t, 2, p.Len())
		p.Purge()
		assertEqual(t, 0, p.Len())
	})

	t.Run("one by tag", func(t *testing.T) {
		p := NewPot[item](WithTTL(time.Minute))

		tags1 := []string{"A", "B", "C", "D", "E"}
		p.Set("1", newItem("1"), tags1...)
		assertIsTrue(t, p.Exists("1"))

		tags2 := []string{"A", "B"}
		p.Set("2", newItem("2"), tags2...)

		p.DropTags("C")
		assertIsFalse(t, p.Exists("1"))
		assertIsTrue(t, p.Exists("2"))
	})

	t.Run("multiple by tag", func(t *testing.T) {
		p := NewPot[item]()

		p.Set("1", newItem("1"), "A")
		p.Set("2", newItem("2"), "A", "B")
		p.Set("3", newItem("3"), "B")
		assertIsTrue(t, p.Exists("1"))
		assertIsTrue(t, p.Exists("2"))

		p.DropTags("A")
		assertIsFalse(t, p.Exists("1"))
		assertIsFalse(t, p.Exists("2"))
		assertIsTrue(t, p.Exists("3"))

		entriesWithTagA, err := p.GetByTag("A")
		assertError(t, err, "tag A should contain no items")
		assertEqual(t, 0, len(entriesWithTagA), "tag A should contain no items")

		entriesWithTagB, err := p.GetByTag("B")
		assertNoError(t, err, "tag B should contain one item")
		assertEqual(t, 1, len(entriesWithTagB), "tag B should contain one item")
	})
}

func TestTaggedEntryExpiryCleanup(t *testing.T) {

	t.Run("expired tagged entry is removed by the scan", func(t *testing.T) {
		p := NewPot[item](WithTTL(time.Second))
		defer func() { _ = p.Close() }()

		const tag = "expiring-tag"
		p.Set(item1.ID, item1, tag)
		assertIsTrue(t, p.Exists(item1.ID), "tagged entry must exist before expiry")

		entries, err := p.GetByTag(tag)
		assertNoError(t, err)
		assertEqual(t, 1, len(entries))

		// Run the same cleanup routine the background ticker triggers, but
		// with a timestamp far in the future so the test does not have to wait
		// for the real TTL. This path holds the entry write lock while
		// cleaning up its tags and used to deadlock on a reentrant RLock.
		p.(*pot[item]).dropExpiredEntries(time.Now().Add(time.Hour))

		assertIsFalse(t, p.Exists(item1.ID), "expired tagged entry must be gone")
		assertEqual(t, 0, p.Len(), "expired entry must be removed from the pot")

		entries, err = p.GetByTag(tag)
		assertError(t, err, "tag must be removed once its last entry expires")
		assertEqual(t, 0, len(entries))
	})

	t.Run("other entries sharing the tag survive", func(t *testing.T) {
		p := NewPot[item](WithTTL(time.Minute))
		defer func() { _ = p.Close() }()

		const tag = "shared-tag"
		p.Set(item1.ID, item1, tag)
		p.Set(item2.ID, item2, tag)

		// Force only item1 to be expired while item2 stays valid.
		k, shard := keyGen(item1.ID)
		e, ok := p.(*pot[item]).shards[shard].GetEntry(k)
		assertIsTrue(t, ok)
		e.rw.Lock()
		e.expiresAt = time.Now().Add(-time.Second).UnixNano()
		e.rw.Unlock()

		p.(*pot[item]).dropExpiredEntries(time.Now())

		assertIsFalse(t, p.Exists(item1.ID), "expired entry must be gone")
		assertIsTrue(t, p.Exists(item2.ID), "other entry must remain")

		entries, err := p.GetByTag(tag)
		assertNoError(t, err, "tag must remain while another entry exists")
		assertEqual(t, 1, len(entries), "only the non-expired entry must be returned")
		assertEqual(t, item2, entries[0])
	})

	t.Run("background ticker removes expired tagged entry", func(t *testing.T) {
		p := NewPot[item](WithTTL(time.Second))
		defer func() { _ = p.Close() }()

		const tag = "ticker-tag"
		p.Set(item1.ID, item1, tag)
		assertIsTrue(t, p.Exists(item1.ID))

		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			if !p.Exists(item1.ID) {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}

		assertIsFalse(t, p.Exists(item1.ID), "ticker scan must remove the expired entry")
		entries, err := p.GetByTag(tag)
		assertError(t, err, "tag must be empty after ticker cleanup")
		assertEqual(t, 0, len(entries))
	})
}

func TestWithTTLOption(t *testing.T) {

	t.Run("initiation", func(t *testing.T) {
		p := new(pot[int])
		WithTTL(time.Second)(p)
		p.init()
		assertEqual(t, time.Second, p.ttl)
	})

	t.Run("overwriting the entry should change ttl", func(t *testing.T) {
		p := NewPot[item](WithTTL(time.Minute))
		p.Set(item1.ID, item1)
		expiresAt, err := p.ExpireTime(item1.ID)
		assertNoError(t, err)

		time.Sleep(time.Microsecond * 50)

		nilExpiresAt, err := p.ExpireTime(item2.ID)
		assertError(t, err, "non-existing entry should have no expiration time")
		assertNotNil(t, nilExpiresAt, "expiration time of missing entry should be nil")

		p.Set(item1.ID, item1)
		newExpiresAt, err := p.ExpireTime(item1.ID)
		assertNoError(t, err, "entry should have expiration time")
		assertNotEqual(t, expiresAt, newExpiresAt, "expiration should be changed")
	})

	t.Run("entries should expire after the given time", func(t *testing.T) {

		p := NewPot[item](WithTTL(3 * time.Second))

		p.Set(item1.ID, item1)

		time.Sleep(time.Second)
		p.Set(item2.ID, item2)

		assertIsTrue(t, p.Exists(item1.ID), "item1 must exist after 1 second")
		assertIsTrue(t, p.Exists(item2.ID), "item2 must exist after insertion")

		time.Sleep(2500 * time.Millisecond)

		p.Set(item3.ID, item3)
		assertIsFalse(t, p.Exists(item1.ID), "item1 must not exist after 2 seconds")
		assertIsTrue(t, p.Exists(item2.ID), "item2 must exist after 1 second")
		assertIsTrue(t, p.Exists(item3.ID), "item3 must exist after insertion")

		time.Sleep(1500 * time.Millisecond)

		assertIsFalse(t, p.Exists(item1.ID), "item1 must not exist after 3 seconds")
		assertIsFalse(t, p.Exists(item2.ID), "item2 must not exist after 2 seconds")
		assertIsTrue(t, p.Exists(item3.ID), "item3 must exist after 1 second")
	})
}
