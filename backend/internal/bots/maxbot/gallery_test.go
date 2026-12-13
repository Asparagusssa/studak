package maxbot

import (
	"encoding/json"
	"gorm.io/gorm"
	"path/filepath"
	"studak/internal/crud"
	"studak/internal/models"
	"testing"
)

func TestMaxGalleryBatchReplacementAndRequiredPrimary(t *testing.T) {
	db, err := testDB(filepath.Join(t.TempDir(), "max-gallery.db"))
	if err != nil {
		t.Fatal(err)
	}
	id := int64(1401)
	user, err := crud.CreateUser(db, crud.CreateUserInput{MaxID: &id, Name: "Анна", Age: 21, MaxContact: "+79991234567", MaxPhotoToken: "old-photo"})
	if err != nil {
		t.Fatal(err)
	}
	bot := &Bot{DB: db, Messenger: &adminTestMessenger{}}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(bot.onStart(id, ""))
	must(bot.onCallback(id, "photo:edit"))
	body := Body{}
	for _, token := range []string{"new-first", "new-second", "new-third", "new-fourth", "new-fifth"} {
		raw, _ := json.Marshal(map[string]string{"token": token})
		body.Attachments = append(body.Attachments, Attachment{Type: "image", Payload: raw})
	}
	must(bot.onMessage(id, body))
	current, err := crud.GetUser(db, user.ID)
	must(err)
	if current.MaxPhotoToken != "old-photo" {
		t.Fatal("live photo changed before Done")
	}
	must(bot.onCallback(id, "photos:done"))
	current, err = crud.GetUser(db, user.ID)
	must(err)
	if current.MaxPhotoToken != "new-first" || len(current.Photos) != 5 {
		t.Fatal("MAX batch replacement failed")
	}
	must(bot.onCallback(id, "photo:edit"))
	must(bot.onCallback(id, "photos:done"))
	current, err = crud.GetUser(db, user.ID)
	must(err)
	if current.MaxPhotoToken != "new-first" {
		t.Fatal("empty replacement deleted required photo")
	}
	must(bot.onCallback(id, "photos:cancel"))
}

func TestFunnelRollbackDoesNotIncrementCounters(t *testing.T) {
	db, err := testDB(filepath.Join(t.TempDir(), "funnel-rollback.db"))
	if err != nil {
		t.Fatal(err)
	}
	bot := &Bot{DB: db, Messenger: &adminTestMessenger{}}
	s, err := bot.session(1411)
	if err != nil {
		t.Fatal(err)
	}
	rollback := db.Transaction(func(tx *gorm.DB) error {
		current := *bot
		current.DB = tx
		s.Step = stepName
		if err := current.saveSession(s); err != nil {
			return err
		}
		return crud.ErrInvalidInput
	})
	if rollback != crud.ErrInvalidInput {
		t.Fatal(rollback)
	}
	var n int64
	if err := db.Model(&models.RegistrationCounter{}).Count(&n).Error; err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatal("rolled back registration changed aggregates")
	}
}
