package telegrambot

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	"studak/internal/bots/maxbot"
	"studak/internal/crud"
	"studak/internal/models"
)

// Compare what the native API receives, including row widths and callback data.
// Shared engine tests alone cannot catch a transport dropping or moving buttons.
func TestMaxAndTelegramNativeScenarioParity(t *testing.T) {
	t.Setenv("ADMIN_TELEGRAM_IDS", "")
	t.Setenv("ADMIN_MAX_IDS", "")
	type action struct{ text, callback string }
	type view struct {
		Text    string
		Buttons [][][3]string
		Photo   bool
	}
	run := func(channel string) []view {
		t.Helper()
		db := testDB(t)
		var mu sync.Mutex
		var messages []view
		normalize := func(data string) string {
			// Single-use tokens differ between independent sessions.
			if action, token, ok := strings.Cut(data, ":"); ok && (action == "publish" || action == "undo") {
				if len(token) != 32 {
					t.Errorf("invalid %s token length: %d", action, len(token))
				}
				return action + ":<token>"
			}
			return data
		}
		api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			defer mu.Unlock()
			mid := len(messages) + 1000
			var body struct {
				Text, Caption string
				Media         struct{ Media, Caption string }
				Photo         string
				ChatID        int64 `json:"chat_id"`
				Markup        struct {
					Rows [][]button `json:"inline_keyboard"`
				} `json:"reply_markup"`
				Attachments []struct {
					Type    string
					Payload struct {
						Rows [][]maxbot.Button `json:"buttons"`
					}
				}
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			if (r.URL.Path == "/messages" && r.Method != http.MethodDelete) ||
				strings.HasSuffix(r.URL.Path, "/editMessageText") || strings.HasSuffix(r.URL.Path, "/editMessageMedia") || strings.HasSuffix(r.URL.Path, "/sendMessage") || strings.HasSuffix(r.URL.Path, "/sendPhoto") {
				v := view{Text: body.Text, Photo: body.Photo != ""}
				if body.Media.Media != "" {
					v.Text, v.Photo = body.Media.Caption, true
				}
				if v.Text == "" {
					v.Text = body.Caption
				}
				for _, row := range body.Markup.Rows {
					var buttons [][3]string
					for _, b := range row {
						buttons = append(buttons, [3]string{b.Text, normalize(b.Data), b.URL})
					}
					v.Buttons = append(v.Buttons, buttons)
				}
				for _, attachment := range body.Attachments {
					if attachment.Type == "image" {
						v.Photo = true
					}
					if attachment.Type != "inline_keyboard" {
						continue
					}
					for _, row := range attachment.Payload.Rows {
						var buttons [][3]string
						for _, b := range row {
							buttons = append(buttons, [3]string{b.Text, normalize(b.Payload), b.URL})
						}
						v.Buttons = append(v.Buttons, buttons)
					}
				}
				// MAX has one extra mandatory contact step before the photo.
				// Compare the remaining prompts independently of their counters.
				v.Text = strings.ReplaceAll(v.Text, "\nКонтакт после взаимности: https://max.ru/u/annaTestContact", "")
				v.Text = strings.ReplaceAll(v.Text, "11/11 ·", "10/10 ·")
				v.Text = strings.ReplaceAll(v.Text, "/11 ·", "/10 ·")
				v.Text = strings.ReplaceAll(v.Text, " · в Telegram: ", " · в мессенджере: ")
				v.Text = strings.ReplaceAll(v.Text, " · в MAX: ", " · в мессенджере: ")
				messages = append(messages, v)
			}
			_, _ = fmt.Fprintf(w, `{"ok":true,"result":{"message_id":%d},"success":true,"message":{"body":{"mid":"%d"}}}`, mid, mid)
		}))
		t.Cleanup(api.Close)
		tg := New(db, "123:fake", "tg-secret")
		tg.Client.BaseURL, tg.Client.HTTP = api.URL, api.Client()
		max := maxbot.New(db, "fake", "max-secret")
		max.Client.BaseURL, max.Client.HTTP = api.URL, api.Client()
		seq := 0
		post := func(a action) {
			t.Helper()
			seq++
			var payload any
			var handler http.Handler
			req := httptest.NewRequest("POST", "/webhook/"+channel, nil)
			if channel == "max" {
				handler = max
				req.Header.Set("X-Max-Bot-Api-Secret", "max-secret")
				if a.callback != "" {
					payload = maxbot.Update{UpdateType: "message_callback", Callback: &maxbot.Callback{CallbackID: fmt.Sprint(seq), User: maxbot.User{UserID: 101}, Payload: a.callback}}
				} else {
					body := maxbot.Body{Mid: fmt.Sprint(seq), Text: a.text}
					if a.text == "PHOTO" {
						body.Text = ""
						body.Attachments = []maxbot.Attachment{{Type: "image", Payload: json.RawMessage(`{"token":"photo-token"}`)}}
					}
					payload = maxbot.Update{UpdateType: "message_created", Message: &maxbot.Message{Sender: maxbot.User{UserID: 101}, Recipient: maxbot.Recipient{ChatType: "dialog"}, Body: body}}
				}
			} else {
				handler = tg
				req.Header.Set("X-Telegram-Bot-Api-Secret-Token", "tg-secret")
				actor := map[string]any{"id": 101}
				msg := map[string]any{"message_id": seq, "from": actor, "chat": map[string]any{"id": 101, "type": "private"}, "text": a.text}
				p := map[string]any{"update_id": seq, "message": msg}
				if a.callback != "" {
					delete(p, "message")
					p["callback_query"] = map[string]any{"id": fmt.Sprint(seq), "from": actor, "message": msg, "data": a.callback}
				}
				if a.text == "PHOTO" {
					delete(msg, "text")
					msg["photo"] = []map[string]any{{"file_id": "photo-token", "width": 800, "height": 800}}
				}
				payload = p
			}
			raw, err := json.Marshal(payload)
			if err != nil {
				t.Fatal(err)
			}
			req.Body = io.NopCloser(bytes.NewReader(raw))
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("%s action %+v: %d %s", channel, a, rec.Code, rec.Body.String())
			}
		}
		for _, a := range []action{{text: "/start"}, {text: "Анна"}, {text: "21"}, {callback: "gender:female"}, {callback: "who:male"}, {text: "Удг"}} {
			post(a)
		}
		var university models.University
		if err := db.Where("short_name = ?", "УдГУ").First(&university).Error; err != nil {
			t.Fatal(err)
		}
		for _, a := range []action{{callback: fmt.Sprintf("uni:%d", university.ID)}, {callback: "mode:all"}, {callback: "interest:skip"}, {callback: "goal:skip"}, {callback: "bio_skip:"}} {
			post(a)
		}
		if channel == "max" {
			mu.Lock()
			contact := messages[len(messages)-1]
			if !strings.Contains(contact.Text, "Контакт") && !strings.Contains(contact.Text, "контакт") {
				t.Fatal("MAX did not request its required contact")
			}
			messages = messages[:len(messages)-1]
			mu.Unlock()
			post(action{text: "https://max.ru/u/annaTestContact"})
			mu.Lock()
			confirm := messages[len(messages)-1]
			messages = messages[:len(messages)-1]
			mu.Unlock()
			if len(confirm.Buttons) < 2 || len(confirm.Buttons[1]) == 0 || !strings.HasPrefix(confirm.Buttons[1][0][1], "contact_confirm:") {
				t.Fatalf("missing MAX contact confirmation: %+v", confirm)
			}
			post(action{callback: confirm.Buttons[1][0][1]})
		}
		post(action{callback: "photo:skip"})
		post(action{text: "PHOTO"})
		post(action{callback: "photos:done"})
		var preview models.BotSession
		if err := db.Where("channel = ? AND external_id = ?", channel, 101).First(&preview).Error; err != nil || preview.PreviewToken == "" {
			t.Fatalf("%s preview missing: %v", channel, err)
		}
		post(action{callback: "publish:" + preview.PreviewToken})
		peerID := int64(202)
		input := crud.CreateUserInput{Name: "Борис", Age: 22, Gender: "male", MyUniversityID: &university.ID}
		if channel == "max" {
			input.MaxID, input.MaxPhotoToken, input.MaxContact = &peerID, "peer-photo", "https://max.ru/u/borisTestContact"
		} else {
			input.TelegramID, input.TelegramPhotoID = &peerID, "peer-photo"
		}
		peer, err := crud.CreateUser(db, input)
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range []action{
			{callback: "menu:home"}, {callback: "menu:feed"},
			{callback: fmt.Sprintf("skip:%d", peer.ID)}, {callback: "menu:incoming"},
			{callback: "menu:who"}, {callback: "who:all"},
			{callback: "menu:filter"}, {callback: "mode:my_only"},
			{callback: "privacy:home"}, {callback: "privacy:pause"},
			{callback: "menu:feed"}, {callback: "privacy:resume"},
			{callback: fmt.Sprintf("block:%d", peer.ID)},
			{callback: fmt.Sprintf("privacy:block:%d", peer.ID)},
			{callback: "privacy:blocked:0"}, {callback: "menu:home"},
		} {
			post(a)
		}
		mu.Lock()
		defer mu.Unlock()
		return append([]view(nil), messages...)
	}
	tg, max := run("telegram"), run("max")
	if len(tg) != len(max) {
		t.Fatalf("message counts differ: TG=%d MAX=%d", len(tg), len(max))
	}
	for i := range tg {
		if !reflect.DeepEqual(tg[i], max[i]) {
			t.Fatalf("message %d differs:\nTelegram: %+v\nMAX: %+v", i, tg[i], max[i])
		}
	}
}
