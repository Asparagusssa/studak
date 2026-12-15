package maxbot

import (
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"studak/internal/crud"
	"studak/internal/models"
)

func TestMaxRegistrationRequiresContactBeforePhotoAndPublication(t *testing.T) {
	for _, contact := range []string{"+79991234567", "https://t.me/anna_test", "https://max.ru/u/annaOpaque"} {
		t.Run(contact, func(t *testing.T) {
			db, err := testDB(filepath.Join(t.TempDir(), "register.db"))
			if err != nil {
				t.Fatal(err)
			}
			var last string
			var mu sync.Mutex
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				mu.Lock()
				last = string(raw)
				mu.Unlock()
				_, _ = io.WriteString(w, `{"success":true,"message":{"body":{"mid":"fake-menu"}}}`)
			}))
			defer api.Close()
			lastBody := func() string { mu.Lock(); defer mu.Unlock(); return last }
			bot := New(db, "fake", "secret")
			bot.Client.BaseURL, bot.Client.HTTP = api.URL, api.Client()
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			s, err := bot.session(601)
			must(err)
			s.Step, s.DraftName, s.DraftAge, s.DraftGender, s.DraftSearchMode = stepBio, "Анна", 21, "female", "all"
			must(bot.saveSession(s))
			must(bot.onMessage(601, Body{Text: "Люблю прогулки"}))
			s, err = bot.session(601)
			must(err)
			if s.Step != stepRegistrationContact || !strings.Contains(lastBody(), "10/11") {
				t.Fatal("registration did not ask for contact")
			}
			must(bot.onMessage(601, Body{Text: "/menu"}))
			s, err = bot.session(601)
			must(err)
			if s.Step != stepRegistrationContact || s.DraftName != "Анна" || !strings.Contains(lastBody(), "10/11") {
				t.Fatal("menu command changed the unfinished registration")
			}
			must(bot.onMessage(601, Body{Text: "пропустить"}))
			token := "photo-before-contact"
			must(bot.finishOnboarding(s, &token))
			if _, err := crud.GetUserByMaxID(db, 601); err != crud.ErrNotFound {
				t.Fatal("published a profile without a contact")
			}
			must(bot.onMessage(601, Body{Text: contact}))
			pending, err := bot.session(601)
			must(err)
			if pending.PendingContact != contact || pending.DraftContact != "" || pending.Step != stepRegistrationContact {
				t.Fatal("contact was saved without confirmation")
			}
			confirmTestContact(t, bot, 601)
			s, err = bot.session(601)
			must(err)
			if s.Step != stepPhoto || s.DraftContact != contact || !strings.Contains(lastBody(), "11/11") {
				t.Fatalf("contact did not advance to photo: %+v", s)
			}
			if _, err := crud.GetUserByMaxID(db, 601); err != crud.ErrNotFound {
				t.Fatal("contact submission published a profile without a photo")
			}
			must(bot.HandleBody(photoUpdate(601, "anna-photo")))
			publishTestProfile(t, bot, 601)
			user, err := crud.GetUserByMaxID(db, 601)
			must(err)
			if user.MaxContact != contact || user.MaxPhotoToken != "anna-photo" || user.Platform() != "max" {
				t.Fatalf("bad published profile: %+v", user)
			}
			must(bot.onCallback(601, "contact:edit"))
			must(bot.onMessage(601, Body{Text: "/menu"}))
			s, err = bot.session(601)
			must(err)
			if s.Step != stepMenu || !strings.Contains(lastBody(), "Моя анкета") {
				t.Fatal("menu command did not leave contact editing")
			}
			user, err = crud.GetUserByMaxID(db, 601)
			must(err)
			if user.MaxContact != contact {
				t.Fatal("menu command changed the saved contact")
			}
		})
	}
}

func TestMaxContactCorrectionInvalidatesOldConfirmation(t *testing.T) {
	db, err := testDB(filepath.Join(t.TempDir(), "confirmation.db"))
	if err != nil {
		t.Fatal(err)
	}
	bot := &Bot{DB: db, Messenger: &adminTestMessenger{}}
	s, err := bot.session(611)
	if err != nil {
		t.Fatal(err)
	}
	s.Step = stepRegistrationContact
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(bot.saveSession(s))
	must(bot.onMessage(611, Body{Text: "https://t.me/wrong_user"}))
	s, err = bot.session(611)
	must(err)
	old := s.ContactToken
	must(bot.onCallback(611, "contact_retry:"+old))
	must(bot.onMessage(611, Body{Text: "+79991234567"}))
	s, err = bot.session(611)
	must(err)
	if s.ContactToken == old || s.DraftContact != "" {
		t.Fatal("contact correction reused confirmation or saved early")
	}
	must(bot.onCallback(611, "contact_confirm:"+old))
	s, err = bot.session(611)
	must(err)
	if s.DraftContact != "" || s.Step != stepRegistrationContact {
		t.Fatal("old contact confirmation advanced registration")
	}
	confirmTestContact(t, bot, 611)
	s, err = bot.session(611)
	must(err)
	if s.DraftContact != "+79991234567" || s.Step != stepPhoto {
		t.Fatal("current contact confirmation failed")
	}
}

func TestUnrelatedSessionSaveDoesNotRestoreOldUndo(t *testing.T) {
	db, err := testDB(filepath.Join(t.TempDir(), "session-state.db"))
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
	create := func(id int64) *models.User {
		u, err := crud.CreateUser(db, crud.CreateUserInput{Name: "User", Age: 21, MaxID: &id, MaxContact: "+79991234567"})
		must(err)
		return u
	}
	owner, first, second := create(621), create(622), create(623)
	session, err := bot.session(621)
	must(err)
	session.UserID = &owner.ID
	session.Step = stepMenu
	must(bot.saveSession(session))
	_, err = bot.recordReaction(session, owner.ID, first.ID, false, false, "", "")
	must(err)
	stale, err := bot.session(621)
	must(err)
	_, err = bot.recordReaction(session, owner.ID, second.ID, false, false, "", "")
	must(err)
	latest := session.UndoToken
	stale.DraftName = "Changed independently"
	must(bot.saveSession(stale))
	saved, err := bot.session(621)
	must(err)
	if saved.UndoToken != latest || saved.UndoReactionID == nil || *saved.UndoReactionID != *session.UndoReactionID {
		t.Fatal("stale wizard save restored earlier undo")
	}
}
