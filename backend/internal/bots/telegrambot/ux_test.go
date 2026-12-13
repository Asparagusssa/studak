package telegrambot

import (
	"encoding/json"
	"fmt"
	"strings"
	"studak/internal/crud"
	"studak/internal/models"
	"testing"
)

func TestPreviewBackAndIndividualProfileEditing(t *testing.T) {
	q := newTGQA(t)
	q.message(801, "/start", nil)
	q.message(801, "Анна", nil)
	q.click(801, "wizard:back:age")
	if s := q.state(801); s.Step != "name" || s.DraftName != "Анна" {
		t.Fatal("back discarded draft")
	}
	q.registerUntilPhoto(801, "Анна", "female")
	q.message(801, "", map[string]any{"photo": []map[string]any{{"file_id": "preview-photo", "width": 800, "height": 900}}})
	q.click(801, "photos:done")
	first := q.state(801)
	if first.Step != "preview" {
		t.Fatal("photo did not lead to preview")
	}
	if _, err := crud.GetUserByTelegramID(q.db, 801); err != crud.ErrNotFound {
		t.Fatal("preview published profile")
	}
	q.click(801, "wizard:back:preview")
	q.click(801, "publish:"+first.PreviewToken)
	if _, err := crud.GetUserByTelegramID(q.db, 801); err != crud.ErrNotFound {
		t.Fatal("old preview bypassed back step")
	}
	q.click(801, "wizard:keep_photo")
	current := q.state(801)
	if current.PreviewToken == first.PreviewToken {
		t.Fatal("preview token was reused")
	}
	q.click(801, "publish:"+current.PreviewToken)
	q.click(801, "publish:"+current.PreviewToken)
	user := q.user(801)
	id := user.ID
	school := *user.MyUniversityID
	q.click(801, "edit:home")
	q.click(801, "edit:name")
	q.message(801, "Аня", nil)
	if u := q.user(801); u.ID != id || u.Name != "Аня" || u.Age != 21 || *u.MyUniversityID != school || u.TelegramPhotoID != "preview-photo" {
		t.Fatal("name edit changed unrelated fields")
	}
	q.click(801, "edit:age")
	q.message(801, "101", nil)
	if q.state(801).Step != "edit_age" {
		t.Fatal("accepted invalid age")
	}
	q.message(801, "22", nil)
	q.click(801, "edit:bio")
	q.message(801, "Книги и прогулки", nil)
	q.click(801, "edit:university")
	q.message(801, "удгц", nil)
	var udgu models.University
	q.must(q.db.Where("short_name = ?", "УдГУ").First(&udgu).Error)
	q.click(801, fmt.Sprintf("edit_uni:%d", udgu.ID))
	if u := q.user(801); u.ID != id || u.Age != 22 || u.Bio != "Книги и прогулки" || *u.MyUniversityID != udgu.ID || u.Name != "Аня" || u.TelegramPhotoID != "preview-photo" {
		t.Fatal("individual edits corrupted profile")
	}
}

func TestConsumedReactionCardCannotReactAgainAfterMatchDeletion(t *testing.T) {
	q := newTGQA(t)
	q.register(811, "Анна", "female")
	q.register(812, "Борис", "male")
	a, b := q.user(811), q.user(812)
	clickCard := func(callback string) {
		q.seq++
		raw, err := json.Marshal(map[string]any{"update_id": q.seq, "callback_query": map[string]any{
			"id": callback, "from": map[string]any{"id": 811}, "message": map[string]any{"message_id": 999, "chat": map[string]any{"id": 811, "type": "private"}}, "data": fmt.Sprintf("like:%d", b.ID),
		}})
		q.must(err)
		q.post(raw)
	}
	clickCard("card-first")
	found := false
	for _, delivery := range q.sent {
		if strings.HasSuffix(delivery.Method, "editMessageReplyMarkup") {
			found = true
			for _, row := range delivery.Buttons {
				for _, button := range row {
					if strings.HasPrefix(button.Data, "like:") || strings.HasPrefix(button.Data, "skip:") {
						t.Fatal("reaction remained on processed card")
					}
				}
			}
		}
	}
	if !found {
		t.Fatal("processed card controls were not edited")
	}
	q.click(812, fmt.Sprintf("like_back:%d", a.ID))
	var count int64
	q.must(q.db.Model(&models.Like{}).Count(&count).Error)
	if count != 0 {
		t.Fatal("mutual likes were retained")
	}
	clickCard("card-repeated-after-match")
	q.must(q.db.Model(&models.Like{}).Count(&count).Error)
	if count != 0 {
		t.Fatal("old card recreated a reaction after match deletion")
	}
}

func TestReferralCreditOnlyAfterPublicationAndOncePerAccount(t *testing.T) {
	q := newTGQA(t)
	q.bot.Engine.Username = "StudakTestBot"
	q.register(821, "Анна", "female")
	q.click(821, "menu:invite")
	inviter := q.user(821)
	if inviter.InviteCode == "" {
		t.Fatal("invite code was not created")
	}
	ad := q.last(821).Text
	if !strings.Contains(ad, "https://t.me/StudakTestBot?start=ref_"+inviter.InviteCode) || !strings.Contains(ad, "Бонусы появятся после запуска") || !strings.Contains(ad, "количества приглашённых") || strings.Contains(ad, "24 часа") || strings.Contains(ad, "Приоритет") {
		t.Fatal("referral promo has wrong link or bonus promise")
	}
	q.message(822, "/start ref_"+inviter.InviteCode, nil)
	n, err := crud.ReferralCount(q.db, inviter.ID)
	q.must(err)
	if n != 0 {
		t.Fatal("credited an unfinished registration")
	}
	q.register(822, "Борис", "male")
	n, err = crud.ReferralCount(q.db, inviter.ID)
	q.must(err)
	if n != 1 {
		t.Fatal("publication did not credit invitation")
	}
	q.message(821, "/start ref_"+inviter.InviteCode, nil)
	q.message(822, "/start ref_"+inviter.InviteCode, nil)
	n, err = crud.ReferralCount(q.db, inviter.ID)
	q.must(err)
	if n != 1 {
		t.Fatal("self/existing account generated credit")
	}
	q.click(822, "privacy:delete")
	step := q.state(822).Step
	q.click(822, "privacy:confirm_delete:"+strings.TrimPrefix(step, "delete:"))
	q.message(822, "/start ref_"+inviter.InviteCode, nil)
	q.register(822, "Борис снова", "male")
	n, err = crud.ReferralCount(q.db, inviter.ID)
	q.must(err)
	if n != 1 {
		t.Fatal("re-registration generated duplicate credit")
	}
}
