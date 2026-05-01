package main

import (
	"sync"
	"time"
)

// AntiSpam mencegah multiple bot instances merespon command yang sama.
// Menggunakan sync.Map untuk concurrent-safe access tanpa mutex.
type AntiSpam struct {
	cache sync.Map // messageID → claimEntry
	ttl   time.Duration
	done  chan struct{}
}

type claimEntry struct {
	owner string
	ts    time.Time
}

func NewAntiSpam(ttl time.Duration) *AntiSpam {
	as := &AntiSpam{ttl: ttl, done: make(chan struct{})}
	go as.cleanup()
	return as
}

// Claim mencoba mengklaim messageID untuk botID tertentu.
// Return true jika bot ini yang pertama mengklaim (boleh merespon).
// Return false jika bot lain sudah mengklaim (harus skip).
func (as *AntiSpam) Claim(messageID, botID string) bool {
	if messageID == "" {
		return true
	}
	entry := claimEntry{owner: botID, ts: time.Now()}
	actual, loaded := as.cache.LoadOrStore(messageID, entry)
	if !loaded {
		return true // First claim
	}
	existing := actual.(claimEntry)
	if time.Since(existing.ts) > as.ttl {
		as.cache.Store(messageID, entry)
		return true // Expired, reclaim
	}
	return existing.owner == botID
}

func (as *AntiSpam) cleanup() {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			as.cache.Range(func(key, value interface{}) bool {
				if time.Since(value.(claimEntry).ts) > as.ttl {
					as.cache.Delete(key)
				}
				return true
			})
		case <-as.done:
			return
		}
	}
}

func (as *AntiSpam) Stop() {
	close(as.done)
}
