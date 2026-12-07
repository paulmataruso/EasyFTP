package hooks

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"sync"
	"time"

	"github.com/paulmataruso/easyftp/internal/authn"
)

// DefaultCredCacheTTL is the T11 verified-credential cache lifetime.
const DefaultCredCacheTTL = 60 * time.Second

const credCacheMax = 10000

// CredCache remembers, for a short time, that a (username, password) pair was
// verified, so a burst of protocol logins (for example WebDAV clients) does
// not run argon2id every time (security.md T11).
//
// The key is HMAC-SHA256 under a per-process random key over the normalised
// username and the password; no password or reusable hash is stored or
// persisted. A hit only skips the password hash and the throttle: the hook
// still reloads the account and re-checks status, security stamp, protocol
// policy and IP rules on every call. Failed attempts are never cached.
// InvalidateUser drops every entry of a user and bumps their generation, which
// the hook uses to refuse a definition compiled concurrently with a change.
type CredCache struct {
	ttl time.Duration
	now func() time.Time
	key [32]byte

	mu      sync.Mutex
	entries map[[32]byte]credEntry
	byUser  map[string]map[[32]byte]struct{}
	gen     map[string]uint64
}

type credEntry struct {
	userID, stamp string
	expires       time.Time
}

// NewCredCache builds a cache; ttl <= 0 uses DefaultCredCacheTTL.
func NewCredCache(ttl time.Duration) *CredCache {
	if ttl <= 0 {
		ttl = DefaultCredCacheTTL
	}
	c := &CredCache{ttl: ttl, now: time.Now, entries: map[[32]byte]credEntry{},
		byUser: map[string]map[[32]byte]struct{}{}, gen: map[string]uint64{}}
	if _, err := rand.Read(c.key[:]); err != nil {
		panic("hooks: no entropy for credential cache key: " + err.Error())
	}
	return c
}

func (c *CredCache) keyOf(username, password string) [32]byte {
	m := hmac.New(sha256.New, c.key[:])
	m.Write([]byte(authn.NormalizeUsername(username)))
	m.Write([]byte{0})
	m.Write([]byte(password))
	var k [32]byte
	copy(k[:], m.Sum(nil))
	return k
}

// Get returns the cached user id and security stamp for a verified pair.
func (c *CredCache) Get(username, password string) (userID, stamp string, ok bool) {
	if c == nil || password == "" {
		return "", "", false
	}
	k := c.keyOf(username, password)
	c.mu.Lock()
	defer c.mu.Unlock()
	e, hit := c.entries[k]
	if !hit {
		return "", "", false
	}
	if !c.now().Before(e.expires) {
		c.dropLocked(k, e.userID)
		return "", "", false
	}
	return e.userID, e.stamp, true
}

// Put records a verified pair.
func (c *CredCache) Put(username, password, userID, stamp string) {
	if c == nil || password == "" || userID == "" {
		return
	}
	k := c.keyOf(username, password)
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.entries) >= credCacheMax {
		now := c.now()
		for kk, e := range c.entries {
			if !now.Before(e.expires) {
				c.dropLocked(kk, e.userID)
			}
		}
		if len(c.entries) >= credCacheMax {
			c.entries = map[[32]byte]credEntry{}
			c.byUser = map[string]map[[32]byte]struct{}{}
		}
	}
	c.entries[k] = credEntry{userID: userID, stamp: stamp, expires: c.now().Add(c.ttl)}
	if c.byUser[userID] == nil {
		c.byUser[userID] = map[[32]byte]struct{}{}
	}
	c.byUser[userID][k] = struct{}{}
}

func (c *CredCache) dropLocked(k [32]byte, userID string) {
	delete(c.entries, k)
	if s := c.byUser[userID]; s != nil {
		delete(s, k)
		if len(s) == 0 {
			delete(c.byUser, userID)
		}
	}
}

// Drop removes one pair (used when a hit no longer validates).
func (c *CredCache) Drop(username, password string) {
	if c == nil {
		return
	}
	k := c.keyOf(username, password)
	c.mu.Lock()
	if e, ok := c.entries[k]; ok {
		c.dropLocked(k, e.userID)
	}
	c.mu.Unlock()
}

// InvalidateUser drops every entry of userID and bumps their generation. It
// implements provision.CacheInvalidator.
func (c *CredCache) InvalidateUser(userID string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	for k := range c.byUser[userID] {
		delete(c.entries, k)
	}
	delete(c.byUser, userID)
	c.gen[userID]++
	c.mu.Unlock()
}

// Generation is the number of invalidations of userID so far.
func (c *CredCache) Generation(userID string) uint64 {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.gen[userID]
}
