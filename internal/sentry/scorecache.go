package sentry

import (
	"container/list"
	"crypto/sha256"
	"slices"
	"sync"

	"github.com/erlidev/eika/internal/sentry/screen"
)

// scoreCacheEntries bounds the scores the gate remembers. An entry is a hash
// and the windows of one text, a few hundred bytes for a fetched page, so the
// bound is a few megabytes.
const scoreCacheEntries = 4096

// scoreCache remembers the guard's windows for texts it has scored, keyed by a
// hash of the guard's identity and the exact text, so the same text sent
// again (a page fetched twice, a memory re-checked, history read again) does
// not reach the guard. It keeps scores, never decisions: the threshold and
// trust are applied to the windows after, so a change to either takes effect
// at once. It holds no text. The least recently used entry goes first.
type scoreCache struct {
	mu    sync.Mutex
	max   int
	order *list.List // front is the most recent
	items map[[sha256.Size]byte]*list.Element
}

type scoreEntry struct {
	key     [sha256.Size]byte
	windows []screen.Window
}

func newScoreCache(limit int) *scoreCache {
	return &scoreCache{max: limit, order: list.New(), items: map[[sha256.Size]byte]*list.Element{}}
}

// scoreKey is the cache key of a text scored by the guard named identity.
func scoreKey(identity, text string) [sha256.Size]byte {
	h := sha256.New()
	h.Write([]byte(identity))
	h.Write([]byte{0})
	h.Write([]byte(text))
	var k [sha256.Size]byte
	h.Sum(k[:0])
	return k
}

func (c *scoreCache) get(key [sha256.Size]byte) ([]screen.Window, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.items[key]
	if !ok {
		return nil, false
	}
	c.order.MoveToFront(el)
	return slices.Clone(el.Value.(*scoreEntry).windows), true
}

func (c *scoreCache) put(key [sha256.Size]byte, windows []screen.Window) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[key]; ok {
		c.order.MoveToFront(el)
		return
	}
	c.items[key] = c.order.PushFront(&scoreEntry{key: key, windows: slices.Clone(windows)})
	for c.order.Len() > c.max {
		oldest := c.order.Back()
		c.order.Remove(oldest)
		delete(c.items, oldest.Value.(*scoreEntry).key)
	}
}
