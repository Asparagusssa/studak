package maxbot

import (
	"path/filepath"
	"strings"
	"studak/internal/crud"
	"testing"
)

func TestMaxDeepLinkCreditsRegistrationAndBuildsForwardablePromo(t *testing.T) {
	db, err := testDB(filepath.Join(t.TempDir(), "referral.db"))
	if err != nil {
		t.Fatal(err)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	id := int64(950)
	inviter, err := crud.CreateUser(db, crud.CreateUserInput{Name: "Анна", Age: 21, MaxID: &id, MaxContact: "+79991234567"})
	must(err)
	code, err := crud.EnsureInviteCode(db, inviter.ID)
	must(err)
	messenger := &verificationUIMessenger{}
	bot := &Bot{DB: db, Username: "StudakMaxBot", Messenger: messenger}
	must(bot.HandleUpdate(Update{UpdateType: "bot_started", Payload: "ref_" + code, User: &User{UserID: 951, Name: "Борис"}}))
	session, err := bot.session(951)
	must(err)
	if session.ReferredByID == nil || *session.ReferredByID != inviter.ID {
		t.Fatal("MAX deep-link payload was not captured")
	}
	session.Step = stepPhoto
	session.DraftName = "Борис"
	session.DraftAge = 21
	session.DraftGender = "male"
	session.DraftSearchMode = "all"
	session.DraftContact = "https://t.me/boris_test"
	must(bot.saveSession(session))
	photo := "photo"
	must(bot.finishOnboarding(session, &photo))
	n, err := crud.ReferralCount(db, inviter.ID)
	must(err)
	if n != 0 {
		t.Fatal("credited preview before publication")
	}
	must(bot.onCallback(951, "publish:"+session.PreviewToken))
	n, err = crud.ReferralCount(db, inviter.ID)
	must(err)
	if n != 1 {
		t.Fatal("MAX invitation not credited")
	}
	before := len(messenger.sent)
	must(bot.onCallback(id, "menu:invite"))
	if len(messenger.sent) != before+1 {
		t.Fatal("invitation should be delivered in one message")
	}
	message := messenger.sent[before]
	if !strings.Contains(message.text, "https://max.ru/StudakMaxBot?start=ref_"+code) || !strings.Contains(message.text, referralPromise) || !strings.Contains(message.text, "завершили регистрацию: 1") {
		t.Fatal("MAX promo link or promise missing")
	}
	clipboard := false
	for _, row := range message.rows {
		for _, button := range row {
			if button.Type == "clipboard" && strings.Contains(button.Payload, "ref_"+code) {
				clipboard = true
			}
		}
	}
	if !clipboard {
		t.Fatal("MAX promo cannot be copied for forwarding")
	}
}
