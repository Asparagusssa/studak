package crud

import (
	"context"
	"log"
	"maps"
	"sync"
	"time"

	"gorm.io/gorm"

	"studak/internal/logx"
	"studak/internal/models"
)

const (
	userCountCacheKey          = "studak:user_count_cache"
	userCountJournalKey        = "studak:user_count_journal"
	UserCountReconcileInterval = time.Minute
)

type universityCountKey struct {
	Channel      string
	UniversityID uint
}
type userCountState struct {
	Exists       bool
	Platform     string
	UniversityID uint
	Banned       bool
}
type userCountChange struct{ Before, After userCountState }
type userCountJournal struct{ Changes []userCountChange }
type userCountSnapshot struct {
	Registered   RegistrationStats
	Visible      RegistrationStats
	Universities map[universityCountKey]int64
}

// UserCountCache holds aggregate counts only, shared by both messenger engines.
// gate lets mutations run concurrently, but prevents a refresh from replacing a
// snapshot between a database commit and application of its incremental delta.
type UserCountCache struct {
	db       *gorm.DB
	gate     sync.RWMutex
	mu       sync.RWMutex
	snapshot userCountSnapshot
}

// EnableUserCountCache loads counts before serving requests and attaches the
// cache to GORM sessions, including WithContext clones and managed transactions.
func EnableUserCountCache(ctx context.Context, db *gorm.DB) (*gorm.DB, *UserCountCache, error) {
	cache := &UserCountCache{db: db.Session(&gorm.Session{})}
	if _, err := cache.Refresh(ctx); err != nil {
		return nil, nil, err
	}
	cachedDB := db.Set(userCountCacheKey, cache).Session(&gorm.Session{})
	stats := cache.registered(false)
	log.Printf("user counts: initialized total=%d banned=%d", stats.Total, stats.Banned)
	return cachedDB, cache, nil
}

func countCache(db *gorm.DB) *UserCountCache {
	value, ok := db.Get(userCountCacheKey)
	if !ok {
		return nil
	}
	cache, _ := value.(*UserCountCache)
	return cache
}
func inSQLTransaction(db *gorm.DB) bool {
	_, ok := db.Statement.ConnPool.(gorm.TxCommitter)
	return ok
}

// UserCountTransaction applies count deltas only after the outer commit.
// Nested savepoint rollbacks discard their own deltas. Callers that compose
// user mutations in a transaction must use this wrapper for immediate counts.
// Unmanaged external transactions never publish uncommitted changes; their
// committed results are picked up by the periodic database reconciliation.
func UserCountTransaction(db *gorm.DB, fn func(*gorm.DB) error) (err error) {
	if value, ok := db.Get(userCountJournalKey); ok {
		journal := value.(*userCountJournal)
		checkpoint := len(journal.Changes)
		success := false
		defer func() {
			if !success {
				journal.Changes = journal.Changes[:checkpoint]
			}
		}()
		err = db.Transaction(fn)
		success = err == nil
		return err
	}
	cache := countCache(db)
	if cache == nil || inSQLTransaction(db) {
		return db.Transaction(fn)
	}
	cache.gate.RLock()
	defer cache.gate.RUnlock()
	journal := &userCountJournal{}
	err = db.Transaction(func(tx *gorm.DB) error {
		return fn(tx.Set(userCountJournalKey, journal).Session(&gorm.Session{}))
	})
	if err == nil && len(journal.Changes) > 0 {
		cache.mu.Lock()
		for _, change := range journal.Changes {
			cache.snapshot.add(change.Before, -1)
			cache.snapshot.add(change.After, 1)
		}
		cache.mu.Unlock()
	}
	return err
}

func userCountContribution(user *models.User) userCountState {
	if user == nil {
		return userCountState{}
	}
	state := userCountState{Exists: true, Platform: user.Platform(), Banned: user.Banned}
	if user.MyUniversityID != nil {
		state.UniversityID = *user.MyUniversityID
	}
	return state
}
func recordUserCountChange(tx *gorm.DB, before, after userCountState) {
	if before == after {
		return
	}
	if value, ok := tx.Get(userCountJournalKey); ok {
		journal := value.(*userCountJournal)
		journal.Changes = append(journal.Changes, userCountChange{Before: before, After: after})
	}
}

func (snapshot *userCountSnapshot) add(state userCountState, delta int64) {
	if !state.Exists {
		return
	}
	add := func(stats *RegistrationStats) {
		stats.Total += delta
		switch state.Platform {
		case "telegram":
			stats.Telegram += delta
		case "max":
			stats.Max += delta
		case "web":
			stats.Web += delta
		}
		if state.Banned {
			stats.Banned += delta
		}
	}
	add(&snapshot.Registered)
	if state.Banned {
		return
	}
	add(&snapshot.Visible)
	if state.UniversityID != 0 && (state.Platform == "telegram" || state.Platform == "max") {
		key := universityCountKey{state.Platform, state.UniversityID}
		snapshot.Universities[key] += delta
		if snapshot.Universities[key] == 0 {
			delete(snapshot.Universities, key)
		}
	}
}

func loadUserCountSnapshot(db *gorm.DB) (userCountSnapshot, error) {
	snapshot := userCountSnapshot{Universities: make(map[universityCountKey]int64)}
	var groups []struct {
		Platform     string
		UniversityID uint
		Banned       bool
		Count        int64
	}
	err := db.Model(&models.User{}).Select(`CASE
 WHEN telegram_id IS NOT NULL AND max_id IS NULL THEN 'telegram'
 WHEN max_id IS NOT NULL AND telegram_id IS NULL THEN 'max'
 WHEN telegram_id IS NULL AND max_id IS NULL THEN 'web'
 ELSE '' END AS platform,
 COALESCE(my_university_id,0) AS university_id, banned, COUNT(*) AS count`).
		Group("platform, my_university_id, banned").Scan(&groups).Error
	if err != nil {
		return snapshot, err
	}
	for _, group := range groups {
		snapshot.add(userCountState{Exists: true, Platform: group.Platform, UniversityID: group.UniversityID, Banned: group.Banned}, group.Count)
	}
	return snapshot, nil
}

// Refresh atomically replaces the cache with one consistent aggregate query.
// Database errors leave the last successful snapshot intact.
func (cache *UserCountCache) Refresh(ctx context.Context) (bool, error) {
	cache.gate.Lock()
	defer cache.gate.Unlock()
	snapshot, err := loadUserCountSnapshot(cache.db.WithContext(ctx))
	if err != nil {
		return false, err
	}
	cache.mu.Lock()
	changed := cache.snapshot.Registered != snapshot.Registered || cache.snapshot.Visible != snapshot.Visible || !maps.Equal(cache.snapshot.Universities, snapshot.Universities)
	cache.snapshot = snapshot
	cache.mu.Unlock()
	return changed, nil
}

// Run checks for drift, including changes made by SQL tools or another process.
func (cache *UserCountCache) Run(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = UserCountReconcileInterval
	}
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		refreshCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		changed, err := cache.Refresh(refreshCtx)
		cancel()
		if err != nil {
			if ctx.Err() == nil {
				logx.Error("user counts reconciliation failed", err)
			}
			continue
		}
		log.Printf("user counts: reconciled corrected=%t total=%d", changed, cache.registered(false).Total)
	}
}

func nonnegativeStats(stats RegistrationStats) RegistrationStats {
	// Out-of-band database changes can temporarily make a local delta negative.
	// Do not display negative counts while waiting for reconciliation.
	stats.Total = max(0, stats.Total)
	stats.Telegram = max(0, stats.Telegram)
	stats.Max = max(0, stats.Max)
	stats.Web = max(0, stats.Web)
	stats.Banned = max(0, stats.Banned)
	return stats
}
func (cache *UserCountCache) registered(visible bool) RegistrationStats {
	cache.mu.RLock()
	defer cache.mu.RUnlock()
	if visible {
		return nonnegativeStats(cache.snapshot.Visible)
	}
	return nonnegativeStats(cache.snapshot.Registered)
}
func (cache *UserCountCache) universities(channel string, ids []uint) map[uint]int64 {
	cache.mu.RLock()
	defer cache.mu.RUnlock()
	result := make(map[uint]int64, len(ids))
	for _, id := range ids {
		if n := cache.snapshot.Universities[universityCountKey{channel, id}]; n > 0 {
			result[id] = n
		}
	}
	return result
}
