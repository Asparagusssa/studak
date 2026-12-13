package crud

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"studak/internal/models"
)

func cachedCountDB(t *testing.T) (*gorm.DB, *UserCountCache) {
	t.Helper()

	now := time.Now()
	var db *gorm.DB
	if dsn := os.Getenv("COUNT_CACHE_POSTGRES_DSN"); dsn != "" {
		admin, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256([]byte(t.TempDir()))
		schema := fmt.Sprintf("counts_%x", sum[:8])
		if err := admin.Exec("CREATE SCHEMA " + schema).Error; err != nil {
			t.Fatal(err)
		}
		pool, _ := admin.DB()
		_ = pool.Close()
		db, err = gorm.Open(postgres.Open(dsn+" search_path="+schema), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
		if err != nil {
			t.Fatal(err)
		}
		if err := db.AutoMigrate(&models.Notification{}, &models.Referral{}, &models.ServiceState{}, &models.University{}, &models.User{}, &models.Like{}, &models.UserBlock{}); err != nil {
			t.Fatal(err)
		}
		sqlDB, _ := db.DB()
		sqlDB.SetMaxOpenConns(8)
		t.Cleanup(func() { _ = sqlDB.Close() })
	} else {
		db = feedDB(t, &now)
		// SQLite serializes writes; Go readers and the reconciler still run concurrently.
		sqlDB, _ := db.DB()
		sqlDB.SetMaxOpenConns(1)
	}
	if err := db.AutoMigrate(&models.BotSession{}); err != nil {
		t.Fatal(err)
	}
	db, cache, err := EnableUserCountCache(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	return db, cache
}
func assertCountsEqualDatabase(t *testing.T, db *gorm.DB, cache *UserCountCache) {
	t.Helper()
	want, err := loadUserCountSnapshot(db)
	if err != nil {
		t.Fatal(err)
	}
	cache.mu.RLock()
	defer cache.mu.RUnlock()
	if cache.snapshot.Registered != want.Registered || cache.snapshot.Visible != want.Visible {
		t.Fatalf("cache=%+v/%+v database=%+v/%+v", cache.snapshot.Registered, cache.snapshot.Visible, want.Registered, want.Visible)
	}
	if len(cache.snapshot.Universities) != len(want.Universities) {
		t.Fatalf("university cache=%v database=%v", cache.snapshot.Universities, want.Universities)
	}
	for key, n := range want.Universities {
		if cache.snapshot.Universities[key] != n {
			t.Fatalf("university %v: got %d want %d", key, cache.snapshot.Universities[key], n)
		}
	}
}

func TestUserCountsIncrementalLifecycleAndNoQueriesOnReads(t *testing.T) {
	db, cache := cachedCountDB(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	a, b := models.University{Name: "А", ShortName: "А"}, models.University{Name: "Б", ShortName: "Б"}
	must(db.Create(&a).Error)
	must(db.Create(&b).Error)
	tg, maxID := int64(801), int64(802)
	user, err := CreateUser(db, CreateUserInput{Name: "Анна", Age: 21, TelegramID: &tg, MyUniversityID: &a.ID})
	must(err)
	_, err = CreateUser(db.WithContext(context.Background()), CreateUserInput{Name: "Борис", Age: 22, MaxID: &maxID, MyUniversityID: &a.ID, MaxContact: "+79991234567"})
	must(err)
	assertCountsEqualDatabase(t, db, cache)
	must(SetProfilePaused(db, user.ID, true))
	visible, err := VisibleRegisteredUsers(db)
	must(err)
	if visible.Total != 2 {
		t.Fatal("pause changed registration counts")
	}
	_, err = UpdateUser(db, user.ID, UpdateUserInput{MyUniversityID: &b.ID})
	must(err)
	old, err := UniversityRegistrations(db, "telegram", []uint{a.ID, b.ID})
	must(err)
	if old[a.ID] != 0 || old[b.ID] != 1 {
		t.Fatalf("university move failed: %v", old)
	}
	must(SetUserBanned(db, user.ID, true))
	must(SetUserBanned(db, user.ID, true))
	all, err := RegisteredUsers(db)
	must(err)
	visible, err = VisibleRegisteredUsers(db)
	must(err)
	if all.Total != 2 || all.Banned != 1 || visible.Total != 1 || visible.Telegram != 0 {
		t.Fatalf("wrong ban counters: all=%+v visible=%+v", all, visible)
	}
	assertCountsEqualDatabase(t, db, cache)
	must(SetUserBanned(db, user.ID, false))
	must(SetUserBanned(db, user.ID, false))
	assertCountsEqualDatabase(t, db, cache)
	session := models.BotSession{Channel: "telegram", ExternalID: tg, UserID: &user.ID, Step: "delete:test"}
	must(db.Create(&session).Error)
	must(DeleteMessengerProfile(db, user.ID, tg, "telegram", "delete:test"))
	assertCountsEqualDatabase(t, db, cache)
	before, err := RegisteredUsers(db)
	must(err)
	if _, err := CreateUser(db, CreateUserInput{Name: "Ошибка", Age: 21, TelegramID: &maxID, MyUniversityID: func() *uint { n := uint(999); return &n }()}); err == nil {
		t.Fatal("invalid registration unexpectedly succeeded")
	}
	after, err := RegisteredUsers(db)
	must(err)
	if before != after {
		t.Fatal("failed registration incremented counts")
	}
	var queries atomic.Int64
	must(db.Callback().Query().Before("gorm:query").Register("test:counter_queries", func(*gorm.DB) { queries.Add(1) }))
	must(db.Callback().Row().Before("gorm:row").Register("test:counter_rows", func(*gorm.DB) { queries.Add(1) }))
	for range 10 {
		_, err = RegisteredUsers(db.WithContext(context.Background()))
		must(err)
		_, err = VisibleRegisteredUsers(db)
		must(err)
		counts, err := UniversityRegistrations(db, "max", []uint{a.ID, b.ID})
		must(err)
		counts[a.ID] = 999 // Returned maps cannot mutate the shared cache.
	}
	if queries.Load() != 0 {
		t.Fatalf("cached reads executed %d SQL queries", queries.Load())
	}
	counts, err := UniversityRegistrations(db, "max", []uint{a.ID})
	must(err)
	if counts[a.ID] != 1 {
		t.Fatal("caller mutated cached map")
	}
}

func TestUserCountsOuterCommitAndNestedRollback(t *testing.T) {
	db, cache := cachedCountDB(t)
	rollback := errors.New("rollback")
	err := UserCountTransaction(db, func(tx *gorm.DB) error {
		user, err := CreateUser(tx, CreateUserInput{Name: "Не сохранится", Age: 20})
		if err != nil {
			return err
		}
		stats, err := RegisteredUsers(db)
		if err != nil {
			return err
		}
		if stats.Total != 0 {
			t.Fatal("published uncommitted registration")
		}
		if err := SetUserBanned(tx, user.ID, true); err != nil {
			return err
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	assertCountsEqualDatabase(t, db, cache)
	err = UserCountTransaction(db, func(tx *gorm.DB) error {
		user, err := CreateUser(tx, CreateUserInput{Name: "Сохранится", Age: 20})
		if err != nil {
			return err
		}
		nested := UserCountTransaction(tx, func(inner *gorm.DB) error {
			if err := SetUserBanned(inner, user.ID, true); err != nil {
				return err
			}
			if _, err := CreateUser(inner, CreateUserInput{Name: "Откат savepoint", Age: 21}); err != nil {
				return err
			}
			return rollback
		})
		if !errors.Is(nested, rollback) {
			return fmt.Errorf("nested rollback: %w", nested)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	assertCountsEqualDatabase(t, db, cache)
	stats, err := RegisteredUsers(db)
	if err != nil || stats.Total != 1 || stats.Banned != 0 {
		t.Fatalf("nested transaction counts=%+v err=%v", stats, err)
	}
}

func TestUserCountsReconcileDriftRestartAndFailedRefresh(t *testing.T) {
	db, cache := cachedCountDB(t)
	_, err := CreateUser(db, CreateUserInput{Name: "Зарегистрирован", Age: 21})
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a maintenance SQL write, bypassing application increments.
	raw := models.User{Name: "SQL-пользователь", Age: 21, WebUUID: "out-of-band", SearchMode: "all"}
	if err := db.Create(&raw).Error; err != nil {
		t.Fatal(err)
	}
	before, err := RegisteredUsers(db)
	if err != nil || before.Total != 1 {
		t.Fatal("unexpected count before reconciliation")
	}
	changed, err := cache.Refresh(context.Background())
	if err != nil || !changed {
		t.Fatalf("drift not corrected: %t / %v", changed, err)
	}
	assertCountsEqualDatabase(t, db, cache)
	changed, err = cache.Refresh(context.Background())
	if err != nil || changed {
		t.Fatalf("unchanged database reported drift: %t / %v", changed, err)
	}
	_, fresh, err := EnableUserCountCache(context.Background(), db.Session(&gorm.Session{}))
	if err != nil {
		t.Fatal(err)
	}
	if fresh.registered(false).Total != 2 {
		t.Fatal("restart did not load database counts")
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := cache.Refresh(canceled); err == nil {
		t.Fatal("canceled refresh unexpectedly succeeded")
	}
	if cache.registered(false).Total != 2 {
		t.Fatal("failed refresh discarded last successful snapshot")
	}
}

func TestUserCountsConcurrentMutationsAndReconciliation(t *testing.T) {
	db, cache := cachedCountDB(t)
	const total = 24
	var wg sync.WaitGroup
	errs := make(chan error, total+1)
	for i := range total {
		wg.Go(func() {
			_, err := CreateUser(db, CreateUserInput{Name: fmt.Sprintf("Студент %d", i), Age: 20})
			if err != nil {
				errs <- err
			}
		})
	}
	wg.Go(func() {
		for range 12 {
			if _, err := cache.Refresh(context.Background()); err != nil {
				errs <- err
				return
			}
			if _, err := RegisteredUsers(db); err != nil {
				errs <- err
				return
			}
		}
	})
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	assertCountsEqualDatabase(t, db, cache)
	if got := cache.registered(false).Total; got != total {
		t.Fatalf("lost or doubled increments: %d", got)
	}
}

func TestUserCountsPeriodicReconciliation(t *testing.T) {
	db, cache := cachedCountDB(t)
	raw := models.User{Name: "Внешняя регистрация", Age: 21, WebUUID: "periodic", SearchMode: "all"}
	if err := db.Create(&raw).Error; err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { cache.Run(ctx, 5*time.Millisecond); close(done) }()
	timeout := time.NewTimer(2 * time.Second)
	defer timeout.Stop()
	poll := time.NewTicker(5 * time.Millisecond)
	defer poll.Stop()
	for cache.registered(false).Total != 1 {
		select {
		case <-timeout.C:
			t.Fatal("periodic worker did not correct drift")
		case <-poll.C:
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("reconciliation worker did not stop")
	}
	assertCountsEqualDatabase(t, db, cache)
}
