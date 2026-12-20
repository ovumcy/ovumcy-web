package main

import (
	"container/list"
	"context"
	"sync"
	"time"
)

// csrfTokenStoreCapacity bounds how many CSRF tokens the server remembers at
// once. Every request that arrives without a CSRF cookie is issued and stored a
// fresh token, so an unauthenticated client could otherwise grow the store
// without limit for as long as the one-hour idle window keeps its entries
// alive. A token is about a hundred bytes, so the cap holds the store to a few
// tens of megabytes. A browser whose token was evicted gets the ordinary CSRF
// refusal on its next form submission and a fresh token with that answer's page.
const csrfTokenStoreCapacity = 100_000

// boundedTokenStore is the CSRF middleware's in-memory token storage with a
// ceiling on its size. Entries are kept in the order they were last written;
// the middleware writes a token with the same idle timeout every time, so that
// order is also the order they expire in. A write at capacity first drops what
// has already expired and then the least recently written entry.
type boundedTokenStore struct {
	mu       sync.Mutex
	capacity int
	now      func() time.Time
	order    *list.List
	entries  map[string]*list.Element
}

type boundedTokenEntry struct {
	key       string
	value     []byte
	expiresAt time.Time
}

func newBoundedTokenStore(capacity int) *boundedTokenStore {
	return &boundedTokenStore{
		capacity: capacity,
		now:      time.Now,
		order:    list.New(),
		entries:  make(map[string]*list.Element),
	}
}

// Len reports how many entries the store currently holds.
func (s *boundedTokenStore) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.entries)
}

func (s *boundedTokenStore) GetWithContext(_ context.Context, key string) ([]byte, error) {
	return s.Get(key)
}

func (s *boundedTokenStore) Get(key string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	element, ok := s.entries[key]
	if !ok {
		return nil, nil
	}
	entry := element.Value.(*boundedTokenEntry)
	if !entry.expiresAt.IsZero() && !s.now().Before(entry.expiresAt) {
		s.removeLocked(element)
		return nil, nil
	}
	return append([]byte(nil), entry.value...), nil
}

func (s *boundedTokenStore) SetWithContext(_ context.Context, key string, val []byte, exp time.Duration) error {
	return s.Set(key, val, exp)
}

func (s *boundedTokenStore) Set(key string, val []byte, exp time.Duration) error {
	if key == "" || len(val) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	var expiresAt time.Time
	if exp > 0 {
		expiresAt = s.now().Add(exp)
	}
	stored := append([]byte(nil), val...)

	if element, ok := s.entries[key]; ok {
		entry := element.Value.(*boundedTokenEntry)
		entry.value = stored
		entry.expiresAt = expiresAt
		s.order.MoveToBack(element)
		return nil
	}

	s.makeRoomLocked()
	s.entries[key] = s.order.PushBack(&boundedTokenEntry{key: key, value: stored, expiresAt: expiresAt})
	return nil
}

// makeRoomLocked leaves space for one more entry: expired entries go first
// (they sit at the front), then the least recently written live ones.
func (s *boundedTokenStore) makeRoomLocked() {
	now := s.now()
	for front := s.order.Front(); front != nil; front = s.order.Front() {
		entry := front.Value.(*boundedTokenEntry)
		if entry.expiresAt.IsZero() || now.Before(entry.expiresAt) {
			break
		}
		s.removeLocked(front)
	}
	for len(s.entries) >= s.capacity {
		front := s.order.Front()
		if front == nil {
			return
		}
		s.removeLocked(front)
	}
}

func (s *boundedTokenStore) removeLocked(element *list.Element) {
	entry := s.order.Remove(element).(*boundedTokenEntry)
	delete(s.entries, entry.key)
}

func (s *boundedTokenStore) DeleteWithContext(_ context.Context, key string) error {
	return s.Delete(key)
}

func (s *boundedTokenStore) Delete(key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if element, ok := s.entries[key]; ok {
		s.removeLocked(element)
	}
	return nil
}

func (s *boundedTokenStore) ResetWithContext(_ context.Context) error {
	return s.Reset()
}

func (s *boundedTokenStore) Reset() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.order.Init()
	s.entries = make(map[string]*list.Element)
	return nil
}

// Close has nothing to release: the store runs no background goroutine.
func (s *boundedTokenStore) Close() error { return nil }
