package telegrambot

import (
	"encoding/json"
	"fmt"
	"strings"
	"studak/internal/crud"
	"studak/internal/models"
	"testing"
)

func (q *tgQA) upload(id int64, token, album string) {
	q.t.Helper()
	extra := map[string]any{"photo": []map[string]any{{"file_id": token, "width": 1000, "height": 1200}}}
	if album != "" {
		extra["media_group_id"] = album
	}
	q.message(id, "", extra)
}
func (q *tgQA) counters(channel string) map[string]int64 {
	q.t.Helper()
	var rows []models.RegistrationCounter
	q.must(q.db.Where("channel = ?", channel).Find(&rows).Error)
	out := map[string]int64{}
	for _, r := range rows {
		out[r.Stage] = r.Count
	}
	return out
}
func (q *tgQA) configureExtras(id int64) {
	q.t.Helper()
	q.click(id, "edit:interests")
	q.click(id, "interest:music")
	q.click(id, "interest:walks")
	q.click(id, "interest:done")
	q.click(id, "edit:goal")
	q.click(id, "goal:friendship")
}

func TestRegistrationAcceptsFivePhotosAndReplacementIsAtomic(t *testing.T) {
	q := newTGQA(t)
	q.registerUntilPhoto(1201, "Анна", "female")
	for i := 1; i <= 5; i++ {
		q.upload(1201, fmt.Sprintf("initial-%d", i), "album-1")
	}
	draft := q.state(1201)
	if len(draft.DraftPhotos) != 5 || draft.DraftPhoto != "initial-1" || draft.Step != "photo" {
		t.Fatal("album did not retain five ordered photos")
	}
	q.upload(1201, "sixth", "album-1")
	if len(q.state(1201).DraftPhotos) != 5 {
		t.Fatal("accepted more than five photos")
	}
	q.publish(1201)
	user := q.user(1201)
	if user.TelegramPhotoID != "initial-1" || len(user.Photos) != 5 {
		t.Fatal("first photo is not primary or gallery incomplete")
	}
	encoded, err := json.Marshal(user)
	q.must(err)
	if strings.Contains(string(encoded), "initial-") {
		t.Fatal("public API leaked native photo tokens")
	}
	before := q.counters("telegram")
	if before["started"] != 1 || before["photo_step"] != 1 || before["photo_added"] != 1 || before["published"] != 1 {
		t.Fatal("registration counters miscounted repeated photo uploads", before)
	}
	q.click(1201, "photo:edit")
	q.upload(1201, "replacement-1", "album-2")
	q.upload(1201, "replacement-2", "album-2")
	if q.user(1201).TelegramPhotoID != "initial-1" || len(q.user(1201).Photos) != 5 {
		t.Fatal("upload changed live gallery before confirmation")
	}
	q.click(1201, "photos:cancel")
	if q.user(1201).TelegramPhotoID != "initial-1" {
		t.Fatal("cancel changed current gallery")
	}
	q.click(1201, "photo:edit")
	q.click(1201, "photos:done")
	if q.user(1201).TelegramPhotoID != "initial-1" {
		t.Fatal("empty batch erased required photo")
	}
	q.upload(1201, "replacement-1", "album-3")
	q.upload(1201, "replacement-2", "album-3")
	q.click(1201, "photos:done")
	updated := q.user(1201)
	if updated.TelegramPhotoID != "replacement-1" || len(updated.Photos) != 2 || updated.Photos[1].Token != "replacement-2" {
		t.Fatal("replacement did not replace the entire gallery")
	}
	if q.counters("telegram")["published"] != 1 {
		t.Fatal("editing gallery counted as another registration")
	}
	for _, row := range q.last(1201).Buttons {
		for _, button := range row {
			if strings.HasPrefix(button.Data, "photos:replace") || strings.HasPrefix(button.Data, "photos:remove") || strings.HasPrefix(button.Data, "photos:primary") {
				t.Fatal("individual photo changes are still offered")
			}
		}
	}
}

func TestNameShortcutInterestsAndRegistrationFunnel(t *testing.T) {
	q := newTGQA(t)
	q.message(1211, "/start", map[string]any{"from": map[string]any{"id": 1211, "first_name": "Аня", "last_name": "Иванова"}})
	if !hasCallback(q.last(1211).Buttons, "name:use") {
		t.Fatal("messenger name shortcut missing")
	}
	q.click(1211, "name:use")
	q.click(1211, "wizard:back:age")
	q.click(1211, "name:use")
	if s := q.state(1211); s.DraftName != "Аня Иванова" || s.Step != "age" {
		t.Fatal("name shortcut did not use messenger name")
	}
	q.message(1211, "21", nil)
	q.click(1211, "gender:female")
	q.click(1211, "who:all")
	q.message(1211, "УдГУ", nil)
	var uni models.University
	q.must(q.db.Where("short_name = ?", "УдГУ").First(&uni).Error)
	q.click(1211, fmt.Sprintf("uni:%d", uni.ID))
	q.click(1211, "mode:all")
	for _, tag := range []string{"music", "games", "sport", "walks", "books"} {
		q.click(1211, "interest:"+tag)
	}
	q.click(1211, "interest:tech")
	if len(q.state(1211).DraftInterests) != 5 {
		t.Fatal("interest limit not enforced")
	}
	q.click(1211, "interest:done")
	q.click(1211, "goal:relationship")
	if !strings.Contains(q.last(1211).Text, "первую встречу") {
		t.Fatal("bio prompts missing")
	}
	q.message(1211, "Люблю настольные игры", nil)
	q.upload(1211, "one-photo", "")
	q.publish(1211)
	user := q.user(1211)
	if len(user.Interests) != 5 || user.Goal != "relationship" {
		t.Fatal("extra profile fields not published")
	}
	c := q.counters("telegram")
	for _, stage := range []string{"started", "name", "age", "gender", "who", "university", "search", "interests", "goal", "bio", "photo_step", "photo_added", "published"} {
		if c[stage] != 1 {
			t.Fatalf("stage %s counted %d times", stage, c[stage])
		}
	}
	q.message(1211, "/menu", nil)
	q.click(1211, "edit:interests")
	q.click(1211, "interest:skip")
	q.click(1211, "edit:goal")
	q.click(1211, "goal:skip")
	if len(q.user(1211).Interests) != 0 || q.user(1211).Goal != "" {
		t.Fatal("optional fields could not be cleared")
	}
	if q.counters("telegram")["published"] != 1 {
		t.Fatal("registered user changed funnel counts")
	}
}

func TestGalleryKeepsRatingAndDoesNotResurrectReactionButtons(t *testing.T) {
	q, api := newScreenQA(t)
	q.register(1221, "Анна", "female")
	q.register(1222, "Борис", "male")
	q.configureExtras(1221)
	q.configureExtras(1222)
	peer := q.user(1222)
	photos := []models.ProfilePhoto{{Token: "peer-1"}, {Token: "peer-2"}, {Token: "peer-3"}}
	_, err := crud.UpdateUser(q.db, peer.ID, crud.UpdateUserInput{Photos: &photos})
	q.must(err)
	q.click(1221, "menu:feed")
	mid, _ := q.pendingCard(1221)
	source := api.snapshot()[mid]
	if !strings.Contains(source.text, "Общие интересы: Музыка, Прогулки") {
		t.Fatal("shared interests not shown")
	}
	q.cardClick(api, 1221, mid, fmt.Sprintf("gallery:%d:1", peer.ID))
	if api.snapshot()[mid].photo != "peer-2" {
		t.Fatal("gallery did not switch in place")
	}
	old := api.snapshot()[mid]
	q.cardClick(api, 1221, mid, fmt.Sprintf("like:%d", peer.ID))
	rated := api.snapshot()[mid]
	if !strings.Contains(rated.text, "Твоя оценка: ❤️ Нравится") || rated.photo != "peer-2" {
		t.Fatal("rating reset photo position or description")
	}
	// Simulate a gallery callback captured before the reaction was acknowledged.
	q.seq++
	raw, err := json.Marshal(map[string]any{"update_id": q.seq, "callback_query": map[string]any{"id": "old-gallery-click", "from": map[string]any{"id": 1221}, "data": fmt.Sprintf("gallery:%d:2", peer.ID), "message": map[string]any{"message_id": mid, "chat": map[string]any{"id": 1221, "type": "private"}, "caption": old.text, "photo": []map[string]any{{"file_id": old.photo}}, "reply_markup": map[string]any{"inline_keyboard": old.rows}}}})
	q.must(err)
	q.post(raw)
	after := api.snapshot()[mid]
	if after.photo != "peer-3" || after.text != rated.text || hasCallback(after.rows, fmt.Sprintf("like:%d", peer.ID)) {
		t.Fatal("stale photo navigation removed verdict or restored voting")
	}
	if len(api.snapshot()) == 0 {
		t.Fatal("gallery removed historical messages")
	}
}

func TestGalleryRespectsChangedVerificationPoolAndStaffRole(t *testing.T) {
	t.Setenv("ADMIN_TELEGRAM_IDS", "")
	q, api := newScreenQA(t)
	q.register(1241, "Анна", "female")
	q.register(1242, "Борис", "male")
	peer := q.user(1242)
	photos := []models.ProfilePhoto{{Token: "first"}, {Token: "second"}}
	_, err := crud.UpdateUser(q.db, peer.ID, crud.UpdateUserInput{Photos: &photos})
	q.must(err)
	q.click(1241, "menu:feed")
	mid, _ := q.pendingCard(1241)
	if api.snapshot()[mid].photo != "first" {
		t.Fatal("missing initial profile photo")
	}
	q.must(q.db.Model(&models.User{}).Where("id = ?", peer.ID).Updates(map[string]any{
		"verified_at": q.db.NowFunc(), "verified_university_id": peer.MyUniversityID, "search_pool": models.SearchPoolVerified,
	}).Error)
	q.cardClick(api, 1241, mid, fmt.Sprintf("gallery:%d:1", peer.ID))
	if api.snapshot()[mid].photo != "first" {
		t.Fatal("stale gallery ignored the verified-only filter")
	}
	q.must(q.db.Create(&models.StaffGrant{Channel: "telegram", ExternalID: 1241, Role: crud.StaffModerator}).Error)
	q.cardClick(api, 1241, mid, fmt.Sprintf("gallery:admin_%d:1", peer.ID))
	if api.snapshot()[mid].photo != "first" {
		t.Fatal("verification moderator received admin gallery access")
	}
}

func TestTelegramAlbumOrderUsesMessageIDsNotWebhookArrival(t *testing.T) {
	q := newTGQA(t)
	q.registerUntilPhoto(1231, "Анна", "female")
	upload := func(mid int, token string) {
		q.t.Helper()
		q.message(1231, "", map[string]any{"message_id": mid, "media_group_id": "album-out-of-order", "photo": []map[string]any{{"file_id": token, "width": 900, "height": 1000}}})
	}
	upload(5002, "second")
	upload(5001, "first")
	upload(5003, "third")
	q.publish(1231)
	if u := q.user(1231); u.TelegramPhotoID != "first" || len(u.Photos) != 3 || u.Photos[1].Token != "second" {
		t.Fatal("arrival order changed primary photo")
	}
}
