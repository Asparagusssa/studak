package maxbot

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"studak/internal/crud"
	"studak/internal/models"
)

func TestMaxNavigationKeepsHistoryAndAnnotatesSkip(t *testing.T) {
	db, err := testDB(filepath.Join(t.TempDir(), "screen.db"))
	if err != nil {
		t.Fatal(err)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	create := func(id int64, name, gender string) *models.User {
		u, err := crud.CreateUser(db, crud.CreateUserInput{MaxID: &id, Name: name, Age: 21, Gender: gender, SearchGender: "all", SearchMode: models.SearchModeAll, MaxPhotoToken: "photo-" + name, MaxContact: "+79991234567"})
		must(err)
		return u
	}
	a, b := create(701, "Анна", "female"), create(702, "Борис", "male")
	type visible struct {
		owner       int64
		text        string
		attachments []Attachment
	}
	var mu sync.Mutex
	messages := map[string]visible{}
	seq := 0
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		var body struct {
			Text        *string      `json:"text"`
			Attachments []Attachment `json:"attachments"`
		}
		mustDecode := json.NewDecoder(r.Body).Decode(&body)
		if mustDecode != nil {
			t.Error(mustDecode)
		}
		mid := r.URL.Query().Get("message_id")
		if r.URL.Path == "/messages" {
			switch r.Method {
			case "POST":
				seq++
				mid = fmt.Sprintf("max-%d", seq)
				id, _ := strconv.ParseInt(r.URL.Query().Get("user_id"), 10, 64)
				messages[mid] = visible{owner: id, text: *body.Text, attachments: body.Attachments}
			case "PUT":
				msg, ok := messages[mid]
				if !ok {
					w.WriteHeader(404)
					_, _ = fmt.Fprint(w, `{"code":"message.not.found"}`)
					return
				}
				if body.Text != nil {
					msg.text = *body.Text
				}
				msg.attachments = body.Attachments
				messages[mid] = msg
			case "DELETE":
				delete(messages, mid)
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "message": map[string]any{"body": map[string]any{"mid": mid}}})
	}))
	defer api.Close()
	bot := New(db, "fake", "secret")
	bot.Client.BaseURL, bot.Client.HTTP = api.URL, api.Client()
	must(bot.onStart(701, ""))
	ref := func() ScreenReference {
		var s models.BotScreen
		must(db.Where("channel = ? AND external_id = ?", "max", 701).First(&s).Error)
		var r ScreenReference
		must(json.Unmarshal([]byte(s.Reference), &r))
		return r
	}
	snapshot := func() map[string]visible {
		mu.Lock()
		defer mu.Unlock()
		r := map[string]visible{}
		for k, v := range messages {
			r[k] = v
		}
		return r
	}
	initial := ref()
	for range 3 {
		must(bot.onCallback(701, "menu:profile"))
		must(bot.onCallback(701, "edit:home"))
		must(bot.onCallback(701, "privacy:home"))
		must(bot.onCallback(701, "menu:home"))
	}
	if ref().ID != initial.ID || len(snapshot()) != 1 {
		t.Fatal("MAX navigation created menu copies")
	}
	must(bot.onCallback(701, "menu:feed"))
	var card string
	var original visible
	for id, msg := range snapshot() {
		if msg.owner == 701 && strings.Contains(msg.text, b.Name) {
			card = id
			original = msg
		}
	}
	if card == "" {
		t.Fatal("feed did not append card")
	}
	must(bot.HandleUpdate(Update{UpdateType: "message_callback", Callback: &Callback{CallbackID: "skip-card", User: User{UserID: 701}, Payload: fmt.Sprintf("skip:%d", b.ID)}, Message: &Message{Body: Body{Mid: card, Text: original.text, Attachments: original.attachments}}}))
	rated := snapshot()[card]
	if !strings.Contains(rated.text, "Твоя оценка: 👎 Пропущено") || len(rated.attachments) == 0 || rated.attachments[0].Type != "image" {
		t.Fatal("MAX skip lost photo or verdict")
	}
	must(bot.sendMatch(701, b))
	var match string
	for id, msg := range snapshot() {
		if msg.owner == 701 && strings.Contains(msg.text, "Симпатия взаимна") {
			match = id
		}
	}
	for range 3 {
		must(bot.onCallback(701, "menu:profile"))
		must(bot.onCallback(701, "menu:home"))
	}
	if snapshot()[card].text != rated.text || snapshot()[match].text == "" {
		t.Fatal("MAX menu consumed history messages")
	}
	// Only the tracked menu can be replaced after a user deletes it.
	current := ref()
	mu.Lock()
	delete(messages, current.ID)
	mu.Unlock()
	must(bot.onCallback(701, "privacy:home"))
	if ref().ID == current.ID || snapshot()[match].text == "" {
		t.Fatal("MAX deleted-menu recovery damaged history")
	}
	var skip models.Like
	must(db.Where("from_user_id = ? AND to_user_id = ?", a.ID, b.ID).First(&skip).Error)
	if skip.IsLike {
		t.Fatal("skip became a like")
	}
}
