package telegrambot

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"studak/internal/bots/maxbot"
	"studak/internal/models"
)

type visibleMessage struct {
	chat        int64
	text, photo string
	rows        [][]button
}
type screenAPI struct {
	mu         sync.Mutex
	next       int64
	messages   map[int64]visibleMessage
	denyDelete bool
	creates    int
}

func (a *screenAPI) serve(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	var body struct {
		Chat    int64           `json:"chat_id"`
		ID      json.RawMessage `json:"message_id"`
		Text    string          `json:"text"`
		Caption string          `json:"caption"`
		Photo   string          `json:"photo"`
		Media   struct {
			Source  string `json:"media"`
			Caption string `json:"caption"`
		} `json:"media"`
		Markup struct {
			Rows [][]button `json:"inline_keyboard"`
		} `json:"reply_markup"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		panic(err)
	}
	id, _ := strconv.ParseInt(strings.Trim(string(body.ID), "\""), 10, 64)
	method := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
	failure := func(text string) {
		w.WriteHeader(400)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error_code": 400, "description": text})
	}
	if method == "deleteMessage" {
		if a.denyDelete {
			failure("Bad Request: message can't be deleted")
			return
		}
		delete(a.messages, id)
	} else if strings.HasPrefix(method, "send") {
		if a.next == 0 {
			a.next = 100000
		}
		a.next++
		id = a.next
		a.creates++
		msg := visibleMessage{chat: body.Chat, text: body.Text, photo: body.Photo, rows: body.Markup.Rows}
		if method == "sendPhoto" {
			msg.text = body.Caption
		}
		a.messages[id] = msg
	} else if strings.HasPrefix(method, "edit") {
		old, ok := a.messages[id]
		if !ok {
			failure("Bad Request: message to edit not found")
			return
		}
		if old.chat != body.Chat {
			failure("wrong chat")
			return
		}
		switch method {
		case "editMessageText":
			old.text = body.Text
		case "editMessageCaption":
			old.text = body.Caption
		case "editMessageMedia":
			old.text = body.Media.Caption
			old.photo = body.Media.Source
		}
		old.rows = body.Markup.Rows
		a.messages[id] = old
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"message_id": id}})
}
func (a *screenAPI) snapshot() map[int64]visibleMessage {
	a.mu.Lock()
	defer a.mu.Unlock()
	result := map[int64]visibleMessage{}
	for id, msg := range a.messages {
		result[id] = msg
	}
	return result
}
func (q *tgQA) screenRef(id int64) maxbot.ScreenReference {
	q.t.Helper()
	var stored models.BotScreen
	q.must(q.db.Where("channel = ? AND external_id = ?", "telegram", id).First(&stored).Error)
	var ref maxbot.ScreenReference
	q.must(json.Unmarshal([]byte(stored.Reference), &ref))
	return ref
}
func (q *tgQA) cardClick(api *screenAPI, id, mid int64, payload string) {
	q.t.Helper()
	msg := api.snapshot()[mid]
	q.seq++
	message := map[string]any{"message_id": mid, "chat": map[string]any{"id": id, "type": "private"}, "text": msg.text, "reply_markup": map[string]any{"inline_keyboard": msg.rows}}
	if msg.photo != "" {
		delete(message, "text")
		message["caption"] = msg.text
		message["photo"] = []map[string]any{{"file_id": msg.photo}}
	}
	raw, err := json.Marshal(map[string]any{"update_id": q.seq, "callback_query": map[string]any{"id": fmt.Sprintf("card-cb-%d", q.seq), "from": map[string]any{"id": id}, "message": message, "data": payload}})
	q.must(err)
	q.post(raw)
}
func TestMenuUpdatesPreserveRatedCardsAndMatchHistory(t *testing.T) {
	q := newTGQA(t)
	api := &screenAPI{messages: map[int64]visibleMessage{}}
	server := httptest.NewServer(http.HandlerFunc(api.serve))
	defer server.Close()
	q.bot.Client.BaseURL, q.bot.Client.HTTP = server.URL, server.Client()
	q.register(901, "Анна", "female")
	q.register(902, "Борис", "male")
	creates := func() int { api.mu.Lock(); defer api.mu.Unlock(); return api.creates }
	count := func(id int64) int {
		n := 0
		for _, m := range api.snapshot() {
			if m.chat == id {
				n++
			}
		}
		return n
	}
	if count(901) != 1 || count(902) != 1 {
		t.Fatal("wizard left copies of navigation")
	}
	for range 3 {
		ref := q.screenRef(901)
		mid, _ := strconv.ParseInt(ref.ID, 10, 64)
		before := creates()
		q.cardClick(api, 901, mid, "privacy:home")
		q.cardClick(api, 901, mid, "menu:home")
		if q.screenRef(901).ID != ref.ID || creates() != before {
			t.Fatal("text navigation sent another menu")
		}
		q.cardClick(api, 901, mid, "menu:profile")
		q.click(901, "edit:home")
		q.click(901, "menu:home")
		if count(901) != 1 {
			t.Fatal("own photo/profile editor left duplicate screens")
		}
	}
	// A new engine instance must reuse the navigation reference saved in the DB.
	q.bot = New(q.db, "123:fake-token", "qa-secret")
	q.bot.Client.BaseURL, q.bot.Client.HTTP = server.URL, server.Client()
	ref := q.screenRef(901)
	q.click(901, "privacy:home")
	if q.screenRef(901).ID != ref.ID || count(901) != 1 {
		t.Fatal("restart lost the menu reference")
	}
	q.click(901, "menu:feed")
	var cardID int64
	for id, m := range api.snapshot() {
		if m.chat == 901 && strings.Contains(m.text, "Борис") && m.photo != "" {
			cardID = id
		}
	}
	if cardID == 0 {
		t.Fatal("feed did not append a photo card")
	}
	q.cardClick(api, 901, cardID, fmt.Sprintf("like:%d", q.user(902).ID))
	rated := api.snapshot()[cardID]
	if !strings.Contains(rated.text, "Твоя оценка: ❤️ Нравится") || rated.photo == "" {
		t.Fatal("liked photo was lost or unmarked")
	}
	q.click(902, "menu:incoming")
	var incomingID int64
	for id, m := range api.snapshot() {
		if m.chat == 902 && strings.Contains(m.text, "Анна") && m.photo != "" {
			incomingID = id
		}
	}
	q.cardClick(api, 902, incomingID, fmt.Sprintf("like_back:%d", q.user(901).ID))
	var matchID int64
	for id, m := range api.snapshot() {
		if m.chat == 901 && strings.Contains(m.text, "Симпатия взаимна") {
			matchID = id
		}
	}
	if matchID == 0 {
		t.Fatal("mutuality message missing")
	}
	var likes int64
	q.must(q.db.Model(&models.Like{}).Count(&likes).Error)
	if likes != 0 {
		t.Fatal("mutual likes were retained in the DB")
	}
	for range 3 {
		q.click(901, "menu:profile")
		q.click(901, "privacy:home")
		q.message(901, "/menu", nil)
	}
	visible := api.snapshot()
	if visible[cardID].text != rated.text || visible[cardID].photo != rated.photo || !strings.Contains(visible[matchID].text, "Симпатия взаимна") {
		t.Fatal("menu navigation changed history")
	}
	// Deleting only navigation should be recovered on the next action.
	ref = q.screenRef(901)
	deleted, _ := strconv.ParseInt(ref.ID, 10, 64)
	api.mu.Lock()
	delete(api.messages, deleted)
	api.mu.Unlock()
	q.click(901, "privacy:home")
	if q.screenRef(901).ID == ref.ID || !strings.Contains(api.snapshot()[matchID].text, "Симпатия взаимна") {
		t.Fatal("deleted-menu recovery damaged history")
	}
}

func TestTelegramLongScreenAndOldMenuRemainUsable(t *testing.T) {
	api := &screenAPI{messages: map[int64]visibleMessage{}}
	server := httptest.NewServer(http.HandlerFunc(api.serve))
	defer server.Close()
	c := NewClient("fake")
	c.BaseURL, c.HTTP = server.URL, server.Client()
	rows := [][]maxbot.Button{{maxbot.CallbackButton("В меню", "menu:home")}}
	text := strings.Repeat("😀", 700)
	ref, err := c.UpdateScreenContext(t.Context(), 77, maxbot.ScreenReference{}, text, rows, map[string]string{"token": "photo"})
	if err != nil || ref.ExtraID == "" || len(api.snapshot()) != 2 {
		t.Fatalf("long profile was truncated: %v", err)
	}
	original := ref
	ref, err = c.UpdateScreenContext(t.Context(), 77, ref, text+"!", rows, map[string]string{"token": "photo2"})
	if err != nil || ref.ID != original.ID || ref.ExtraID != original.ExtraID || len(api.snapshot()) != 2 {
		t.Fatal("long photo editor multiplied messages")
	}
	ref, err = c.UpdateScreenContext(t.Context(), 77, ref, "Меню", rows, nil)
	if err != nil || len(api.snapshot()) != 1 {
		t.Fatal("long photo screen was not cleaned up")
	}
	api.mu.Lock()
	api.denyDelete = true
	api.mu.Unlock()
	ref.Refresh = true
	_, err = c.UpdateScreenContext(t.Context(), 77, ref, "Новое меню", rows, nil)
	if err != nil {
		t.Fatal("menu stopped working after Telegram deletion deadline", err)
	}
	active := 0
	for _, m := range api.snapshot() {
		if len(m.rows) > 0 {
			active++
		}
	}
	if active != 1 {
		t.Fatal("old menu controls remained active")
	}
}

func TestTelegramExpiredLongPhotoScreenCanReturnToMenu(t *testing.T) {
	api := &screenAPI{messages: map[int64]visibleMessage{}}
	server := httptest.NewServer(http.HandlerFunc(api.serve))
	defer server.Close()
	c := NewClient("fake")
	c.BaseURL, c.HTTP = server.URL, server.Client()
	rows := [][]maxbot.Button{{maxbot.CallbackButton("Меню", "menu:home")}}
	ref, err := c.UpdateScreenContext(t.Context(), 78, maxbot.ScreenReference{}, strings.Repeat("а", 1100), rows, map[string]string{"token": "photo"})
	if err != nil {
		t.Fatal(err)
	}
	api.mu.Lock()
	api.denyDelete = true
	api.mu.Unlock()
	_, err = c.UpdateScreenContext(t.Context(), 78, ref, "Меню", rows, nil)
	if err != nil {
		t.Fatal(err)
	}
	active := 0
	for _, msg := range api.snapshot() {
		if len(msg.rows) > 0 {
			active++
		}
	}
	if active != 1 {
		t.Fatal("expired photo screen left active controls")
	}
}
