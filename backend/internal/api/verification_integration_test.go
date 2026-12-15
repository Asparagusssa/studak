package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"studak/internal/bots/maxbot"
	"studak/internal/bots/telegrambot"
	"studak/internal/crud"
	"studak/internal/models"
)

type verificationButton struct {
	Text    string `json:"text"`
	Data    string `json:"callback_data"`
	Payload string `json:"payload"`
}

func (b verificationButton) callback() string {
	if b.Data != "" {
		return b.Data
	}
	return b.Payload
}

type verificationChatMessage struct {
	recipient int64
	text      string
	photo     string
	buttons   [][]verificationButton
}

// Exercise the feature through Gin's webhook routes, both event formats, and
// both message clients. Only the messenger APIs are substituted.
func TestStudentVerificationThroughBothMessengerInterfaces(t *testing.T) {
	for _, channel := range []string{"telegram", "max"} {
		t.Run(channel, func(t *testing.T) {
			testStudentVerificationInterface(t, channel)
		})
	}
}

func testStudentVerificationInterface(t *testing.T, channel string) {
	const (
		ownerID       = 701
		memberID      = 801
		otherMemberID = 802
		proof         = "separate-verification-photo"
	)

	t.Setenv("ADMIN_TELEGRAM_IDS", strconv.Itoa(ownerID))
	t.Setenv("ADMIN_MAX_IDS", strconv.Itoa(ownerID))
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "verification.db")+"?_pragma=foreign_keys(1)"), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatal(err)
	}
	sql, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sql.Close() })

	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(db.AutoMigrate(
		&models.RegistrationCounter{}, &models.Report{}, &models.BotScreen{}, &models.Notification{}, &models.Referral{},
		&models.ServiceState{}, &models.University{}, &models.User{}, &models.Like{}, &models.MatchCooldown{},
		&models.BotSession{}, &models.UserBlock{}, &models.MaxWebhookEvent{},
		&models.StudentVerificationRequest{}, &models.StaffGrant{}, &models.StaffAudit{}, &models.StaffPolicyLock{},
	))
	must(db.Create(&models.ServiceState{ID: 1, Started: true}).Error)
	must(db.Create(&models.StaffPolicyLock{ID: 1}).Error)

	university := models.University{Name: "Тестовый университет", ShortName: "ТУ"}
	must(db.Create(&university).Error)
	newMember := func(id int64, name string) *models.User {
		t.Helper()
		input := crud.CreateUserInput{Name: name, Age: 20, MyUniversityID: &university.ID}
		if channel == "telegram" {
			input.TelegramID, input.TelegramPhotoID = &id, "public-telegram-photo"
		} else {
			input.MaxID, input.MaxPhotoToken, input.MaxContact = &id, "public-max-photo", "https://max.ru/u/testMember"
		}
		user, err := crud.CreateUser(db, input)
		must(err)
		return user
	}
	member := newMember(memberID, "Анна")
	otherMember := newMember(otherMemberID, "Михаил")

	var mu sync.Mutex
	var messages []verificationChatMessage
	recipients := map[string]int64{}
	messenger := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		mid := len(messages) + 1000
		sendsMessage := (r.URL.Path == "/messages" && r.Method != http.MethodDelete) ||
			strings.HasSuffix(r.URL.Path, "/editMessageText") || strings.HasSuffix(r.URL.Path, "/editMessageMedia") ||
			strings.HasSuffix(r.URL.Path, "/sendMessage") || strings.HasSuffix(r.URL.Path, "/sendPhoto")
		if sendsMessage {
			var payload struct {
				Text, Caption string
				Media         struct{ Media, Caption string }
				Photo         string
				ChatID        int64 `json:"chat_id"`
				Markup        struct {
					Rows [][]verificationButton `json:"inline_keyboard"`
				} `json:"reply_markup"`
				Attachments []struct {
					Type    string
					Payload struct {
						Token string
						Rows  [][]verificationButton `json:"buttons"`
					}
				}
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Error(err)
				http.Error(w, "bad fixture message", http.StatusBadRequest)
				return
			}
			msg := verificationChatMessage{payload.ChatID, payload.Text, payload.Photo, payload.Markup.Rows}
			if payload.Media.Media != "" {
				msg.text, msg.photo = payload.Media.Caption, payload.Media.Media
			}
			if msg.text == "" {
				msg.text = payload.Caption
			}
			if r.URL.Path == "/messages" {
				msg.recipient, _ = strconv.ParseInt(r.URL.Query().Get("user_id"), 10, 64)
				if r.Method == http.MethodPut {
					msg.recipient = recipients[r.URL.Query().Get("message_id")]
				} else {
					recipients[strconv.Itoa(mid)] = msg.recipient
				}
				for _, attachment := range payload.Attachments {
					switch attachment.Type {
					case "image":
						msg.photo = attachment.Payload.Token
					case "inline_keyboard":
						msg.buttons = attachment.Payload.Rows
					}
				}
			}
			for _, row := range msg.buttons {
				for _, button := range row {
					if channel == "telegram" && len(button.callback()) > 64 {
						t.Errorf("Telegram callback exceeds 64 bytes: %q", button.callback())
					}
				}
			}
			messages = append(messages, msg)
		}
		_, _ = fmt.Fprintf(w, `{"ok":true,"result":{"message_id":%d},"success":true,"message":{"body":{"mid":"%d"}}}`, mid, mid)
	}))
	t.Cleanup(messenger.Close)
	tg := telegrambot.New(db, "123:fake", "tg-test-secret")
	tg.Client.BaseURL, tg.Client.HTTP = messenger.URL, messenger.Client()
	max := maxbot.New(db, "fake", "max-test-secret")
	max.Client.BaseURL, max.Client.HTTP = messenger.URL, messenger.Client()
	router := NewRouter(db, Config{APIToken: "integration-test-token", Telegram: tg, Max: max})
	seq := 0
	post := func(id int64, text, callback, photo string) {
		t.Helper()
		seq++
		nonce := fmt.Sprintf("verification-%d", seq)
		var payload any
		var route, secretHeader, secret string
		if channel == "telegram" {
			route, secretHeader, secret = "/webhook/tg", "X-Telegram-Bot-Api-Secret-Token", "tg-test-secret"
			actor := map[string]any{"id": id}
			msg := map[string]any{"message_id": seq, "from": actor, "chat": map[string]any{"id": id, "type": "private"}, "text": text}
			if photo != "" {
				msg["photo"] = []map[string]any{{"file_id": photo, "width": 500, "height": 500}}
			}
			event := map[string]any{"update_id": seq}
			if callback == "" {
				event["message"] = msg
			} else {
				event["callback_query"] = map[string]any{"id": nonce, "from": actor, "message": msg, "data": callback}
			}
			payload = event
		} else {
			route, secretHeader, secret = "/webhook/max", "X-Max-Bot-Api-Secret", "max-test-secret"
			actor := maxbot.User{UserID: id}
			if callback != "" {
				payload = maxbot.Update{UpdateType: "message_callback", Callback: &maxbot.Callback{CallbackID: nonce, User: actor, Payload: callback}}
			} else {
				body := maxbot.Body{Mid: nonce, Text: text}
				if photo != "" {
					raw, err := json.Marshal(map[string]string{"token": photo})
					must(err)
					body.Attachments = []maxbot.Attachment{{Type: "image", Payload: raw}}
				}
				payload = maxbot.Update{UpdateType: "message_created", Message: &maxbot.Message{
					Sender: actor, Recipient: maxbot.Recipient{ChatType: "dialog"}, Body: body,
				}}
			}
		}
		raw, err := json.Marshal(payload)
		must(err)
		req := httptest.NewRequest(http.MethodPost, route, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(secretHeader, secret)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s action %q %q: HTTP %d: %s", channel, text, callback, rec.Code, rec.Body.String())
		}
	}
	last := func(recipient int64) verificationChatMessage {
		t.Helper()
		mu.Lock()
		defer mu.Unlock()
		for i := len(messages) - 1; i >= 0; i-- {
			if messages[i].recipient == recipient {
				return messages[i]
			}
		}
		t.Fatalf("no message for %d", recipient)
		return verificationChatMessage{}
	}
	findButton := func(id int64, label string) string {
		t.Helper()
		msg := last(id)
		for _, row := range msg.buttons {
			for _, button := range row {
				if strings.Contains(button.Text, label) {
					return button.callback()
				}
			}
		}
		t.Fatalf("missing button %q in %q: %+v", label, msg.text, msg.buttons)
		return ""
	}
	click := func(id int64, label string) {
		t.Helper()
		post(id, "", findButton(id, label), "")
	}
	menu := func(id int64, label string) {
		t.Helper()
		post(id, "/menu", "", "")
		rows := last(id).buttons
		if len(rows) < 3 || len(rows[1]) != 2 || rows[1][0].Text != "💌 Лайки" || rows[1][1].Text != "Моя анкета" {
			t.Fatalf("likes and profile must share a row: %+v", rows)
		}
		if len(rows[2]) != 1 || !strings.Contains(rows[2][0].Text, label) {
			t.Fatalf("%q must be on its own row below likes and profile: %+v", label, rows)
		}
	}

	patchMember := func(body string, want int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPatch, fmt.Sprintf("/users/%d", member.ID), strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer integration-test-token")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("profile update %s: expected %d, got %d: %s", body, want, rec.Code, rec.Body.String())
		}
	}
	patchMember(`{"search_pool":"verified"}`, http.StatusForbidden)
	patchMember(`{"student_verified":true}`, http.StatusBadRequest)

	menu(memberID, "🛡 Верификация")
	verificationScreen := findButton(memberID, "🛡 Верификация")
	post(memberID, "", verificationScreen, "")
	if msg := strings.ToLower(last(memberID).text); !strings.Contains(msg, "проверен") {
		t.Fatalf("verification screen should explain what it unlocks: %q", msg)
	}
	click(memberID, "Отправить подтверждение")
	click(memberID, "Отмена")
	click(memberID, "Отправить подтверждение")
	post(memberID, "", "", proof)
	if got := last(memberID).photo; got != proof {
		t.Fatalf("expected the private proof preview, got %q", got)
	}
	click(memberID, "Отправить на проверку")
	click(memberID, "Отменить заявку")
	menu(memberID, "Верификация")
	click(memberID, "Верификация")
	click(memberID, "Отправить подтверждение")
	post(memberID, "", "", proof)
	click(memberID, "Отправить на проверку")

	post(ownerID, "/admin", "", "")
	click(ownerID, "Проверка учёбы")
	click(ownerID, "Очередь")
	if got := last(ownerID).photo; got != proof {
		t.Fatalf("the moderator should receive the correct platform proof, got %q", got)
	}
	approve := findButton(ownerID, "Подтвердить учёбу")

	// Try the original admin callback from a normal account.
	post(otherMemberID, "", approve, "")
	user, err := crud.GetUser(db, member.ID)
	must(err)
	if user.IsStudentVerified() {
		t.Fatal("an ordinary account approved a verification request")
	}

	post(ownerID, "", approve, "")
	click(ownerID, "Подтвердить")
	menu(memberID, "Только проверенные")
	click(memberID, "Только проверенные")
	click(memberID, "Только проверенные")
	user, err = crud.GetUser(db, member.ID)
	must(err)
	if !user.IsStudentVerified() || user.SearchPool != "verified" {
		t.Fatalf("approval or filter did not persist: approved=%v pool=%q", user.IsStudentVerified(), user.SearchPool)
	}
	if user.TelegramPhotoID == proof || user.MaxPhotoToken == proof {
		t.Fatal("the verification proof replaced the public profile photo")
	}

	// A stale button cannot bridge the closed pool, even when it came from an
	// earlier card shown before the member enabled the filter.
	post(otherMemberID, "", "verify:only", "")
	menu(otherMemberID, "Верификация")
	post(otherMemberID, "", fmt.Sprintf("like:%d", member.ID), "")
	var likes int64
	must(db.Model(&models.Like{}).Where("from_user_id = ? AND to_user_id = ?", otherMember.ID, member.ID).Count(&likes).Error)
	if likes != 0 {
		t.Fatal("stale profile button created a reaction across the closed pool")
	}

	menu(otherMemberID, "Верификация")
	click(otherMemberID, "Верификация")
	click(otherMemberID, "Отправить подтверждение")
	post(otherMemberID, "", "", "different-proof")
	click(otherMemberID, "Отправить на проверку")
	post(ownerID, "/admin", "", "")
	click(ownerID, "Проверка учёбы")
	click(ownerID, "Очередь")
	click(ownerID, "Подтвердить учёбу")
	click(ownerID, "Подтвердить")
	post(memberID, "", "menu:feed", "")
	if msg := last(memberID); !strings.Contains(msg.text, "Михаил") || msg.photo == "different-proof" {
		t.Fatalf("verified feed should show the verified candidate and only their profile photo: %+v", msg)
	}
	click(memberID, "❤️")
	menu(otherMemberID, "Только проверенные")
	click(otherMemberID, "Лайки")
	if msg := last(otherMemberID); !strings.Contains(msg.text, "Анна") {
		t.Fatalf("incoming verified like was not shown: %+v", msg)
	}
	click(otherMemberID, "❤️")
	for _, id := range []int64{memberID, otherMemberID} {
		if msg := last(id); !strings.Contains(msg.text, "Симпатия взаимна") {
			t.Fatalf("participant %d did not see the match: %+v", id, msg)
		}
		post(id, "", "menu:feed", "")
		if msg := last(id); !strings.Contains(msg.text, "Новых анкет") {
			t.Fatalf("participant %d saw a profile right after a match: %+v", id, msg)
		}
	}
}
