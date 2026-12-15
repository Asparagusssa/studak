package crud

import (
	"context"
	"errors"
	"fmt"
	"gorm.io/gorm"
	"studak/internal/models"
	"sync"
	"testing"
	"time"
)

func TestLaunchBatchIsAtomicIdempotentAndIncludesPausedUsers(t *testing.T) {
	now := time.Now()
	db := feedDB(t, &now)
	if err := db.Model(&models.ServiceState{}).Where("id = ?", 1).Update("started", false).Error; err != nil {
		t.Fatal(err)
	}
	for i, channel := range []string{"telegram", "max", "telegram", "web"} {
		id := int64(900 + i)
		input := CreateUserInput{Name: fmt.Sprint(i), Age: 21}
		if channel == "telegram" {
			input.TelegramID = &id
		} else if channel == "max" {
			input.MaxID = &id
			input.MaxContact = "+79991234567"
		}
		u, err := CreateUser(db, input)
		if err != nil {
			t.Fatal(err)
		}
		if i == 1 {
			if err := SetProfilePaused(db, u.ID, true); err != nil {
				t.Fatal(err)
			}
		}
		if i == 2 {
			if err := SetUserBanned(db, u.ID, true); err != nil {
				t.Fatal(err)
			}
		}
	}
	rollback := errors.New("rollback")
	if err := db.Transaction(func(tx *gorm.DB) error {
		if err := StartDating(tx); err != nil {
			return err
		}
		return rollback
	}); !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	started, err := DatingStarted(db)
	if err != nil || started {
		t.Fatal("launch survived rollback")
	}
	var count int64
	db.Model(&models.Notification{}).Count(&count)
	if count != 0 {
		t.Fatal("rolled-back launch left delivery tasks")
	}
	if err := StartDating(db); err != nil {
		t.Fatal(err)
	}
	if err := StartDating(db); err != nil {
		t.Fatal(err)
	}
	var jobs []models.Notification
	if err := db.Where("kind = ?", "launch").Order("id").Find(&jobs).Error; err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 2 || jobs[0].Channel != "telegram" || jobs[1].Channel != "max" {
		t.Fatalf("wrong launch audience: %+v", jobs)
	}
	job, err := ClaimNextNotification(db, "telegram")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ClaimNextNotification(db, "telegram"); !errors.Is(err, ErrNotFound) {
		t.Fatal("task leased twice")
	}
	if err := AckNotification(db, job); err != nil {
		t.Fatal(err)
	}
	if err := StartDating(db); err != nil {
		t.Fatal(err)
	}
	db.Model(&models.Notification{}).Where("kind = ?", "launch").Count(&count)
	if count != 1 {
		t.Fatal("launch re-created an acknowledged notification")
	}
}
func TestMatchDeliveryDoesNotHoldTransactionAcrossSend(t *testing.T) {
	now := time.Now()
	db := feedDB(t, &now)
	pool, _ := db.DB()
	pool.SetMaxOpenConns(1)
	a := feedUser(t, db, "А", "male", "all", 21)
	b := feedUser(t, db, "Б", "female", "all", 20)
	if _, err := SetLike(db, a.ID, b.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := SetLike(db, b.ID, a.ID, true); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	sent := 0
	err := DeliverPendingMatch(db.WithContext(ctx), a.ID, b.ID, func(recipient, peer *models.User) error {
		name := recipient.Name + "!"
		if _, err := UpdateUser(db.WithContext(ctx), recipient.ID, UpdateUserInput{Name: &name}); err != nil {
			return err
		}
		sent++
		return nil
	})
	if err != nil || sent != 2 {
		t.Fatalf("delivery held connection/lock across send: sent=%d err=%v", sent, err)
	}
}
func TestQueuedMatchDeliveryStartsCooldownAfterBothAcknowledgements(t *testing.T) {
	now := time.Now().UTC()
	db := feedDB(t, &now)
	a := feedUser(t, db, "А", "male", "all", 21)
	b := feedUser(t, db, "Б", "female", "all", 20)
	for _, pair := range [][2]uint{{a.ID, b.ID}, {b.ID, a.ID}} {
		if _, err := SetLike(db, pair[0], pair[1], true); err != nil {
			t.Fatal(err)
		}
	}
	for _, wantCooldown := range []bool{false, true} {
		job, err := claimNotification(db, "web", "kind = ?", "match")
		if err != nil {
			t.Fatal(err)
		}
		if err := AckNotification(db, job); err != nil {
			t.Fatal(err)
		}
		active, err := matchCoolingDown(db, a.ID, b.ID)
		if err != nil || active != wantCooldown {
			t.Fatalf("cooldown active=%v after acknowledgement, want %v: %v", active, wantCooldown, err)
		}
	}
	for _, pair := range [][2]uint{{a.ID, b.ID}, {b.ID, a.ID}} {
		if _, err := AssessmentCandidate(db, pair[0], pair[1], false, false); !errors.Is(err, ErrNoProfiles) {
			t.Fatalf("saved card was eligible during the cooldown: %v", err)
		}
	}
}

func TestNotificationLeaseRetryDelayAndStaleAcknowledgement(t *testing.T) {
	now := time.Now()
	db := feedDB(t, &now)
	id := int64(901)
	user, err := CreateUser(db, CreateUserInput{Name: "Анна", Age: 21, TelegramID: &id})
	if err != nil {
		t.Fatal(err)
	}
	if err := EnqueueNotification(db, models.Notification{Key: "test:lease", Kind: "launch", Channel: "telegram", RecipientID: user.ID}); err != nil {
		t.Fatal(err)
	}
	first, err := ClaimNextNotification(db, "telegram")
	if err != nil {
		t.Fatal(err)
	}
	if err := RetryNotification(db, first, time.Minute, false); err != nil {
		t.Fatal(err)
	}
	if _, err := ClaimNextNotification(db, "telegram"); !errors.Is(err, ErrNotFound) {
		t.Fatal("retry ignored server delay")
	}
	now = now.Add(time.Minute)
	second, err := ClaimNextNotification(db, "telegram")
	if err != nil {
		t.Fatal(err)
	}
	if second.LeaseToken == first.LeaseToken {
		t.Fatal("lease token reused")
	}
	if err := AckNotification(db, first); err != nil {
		t.Fatal(err)
	}
	var count int64
	db.Model(&models.Notification{}).Count(&count)
	if count != 1 {
		t.Fatal("stale worker removed another worker's lease")
	}
	if err := AckNotification(db, second); err != nil {
		t.Fatal(err)
	}
}
func TestNotificationClaimsAreExclusive(t *testing.T) {
	now := time.Now()
	db := feedDB(t, &now)
	pool, _ := db.DB()
	pool.SetMaxOpenConns(1)
	id := int64(990)
	user, err := CreateUser(db, CreateUserInput{Name: "Анна", Age: 21, TelegramID: &id})
	if err != nil {
		t.Fatal(err)
	}
	for i := range 8 {
		if err := EnqueueNotification(db, models.Notification{Key: fmt.Sprint(i), Kind: "launch", Channel: "telegram", RecipientID: user.ID}); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	results := make(chan uint, 8)
	errs := make(chan error, 8)
	for range 8 {
		wg.Go(func() {
			job, err := ClaimNextNotification(db, "telegram")
			if err != nil {
				errs <- err
				return
			}
			results <- job.ID
		})
	}
	wg.Wait()
	close(results)
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	seen := map[uint]bool{}
	for id := range results {
		if seen[id] {
			t.Fatal("duplicate lease")
		}
		seen[id] = true
	}
	if len(seen) != 8 {
		t.Fatal("lost queued notifications")
	}
}

func TestDeadNotificationsExpireWithoutRetainingMutualHistory(t *testing.T) {
	now := time.Now()
	db := feedDB(t, &now)
	a := feedUser(t, db, "А", "male", "all", 21)
	b := feedUser(t, db, "Б", "female", "all", 20)
	if _, err := SetLike(db, a.ID, b.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := SetLike(db, b.ID, a.ID, true); err != nil {
		t.Fatal(err)
	}
	job, err := ClaimNextNotification(db, "web")
	if err != nil {
		t.Fatal(err)
	}
	// The first queued task can be an older incoming-like notice; expire a match task explicitly.
	if job.Kind != "match" {
		job, err = claimNotification(db, "web", "kind = ?", "match")
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := RetryNotification(db, job, 0, true); err != nil {
		t.Fatal(err)
	}
	now = now.Add(8 * 24 * time.Hour)
	if err := CleanupDeadNotifications(db); err != nil {
		t.Fatal(err)
	}
	var mutual int64
	db.Model(&models.Like{}).Where("is_mutual = ?", true).Count(&mutual)
	if mutual != 0 {
		t.Fatal("expired unreachable pair remained as match history")
	}
}
