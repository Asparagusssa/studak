package telegrambot

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"studak/internal/bots/maxbot"
	"studak/internal/models"
)

func TestRegistrationScreenFollowsInputAndHighlightsContinuation(t *testing.T) {
	q := newTGQA(t)
	api := &screenAPI{messages: map[int64]visibleMessage{}}
	server := httptest.NewServer(http.HandlerFunc(api.serve))
	defer server.Close()
	q.bot.Client.BaseURL, q.bot.Client.HTTP = server.URL, server.Client()
	const owner int64 = 1801
	q.message(owner, "/start", nil)
	input := func(text, photo string) {
		t.Helper()
		old := q.screenRef(owner)
		api.mu.Lock()
		q.seq = max(q.seq, int(api.next))
		mid := int64(q.seq + 1)
		api.next = mid
		api.messages[mid] = visibleMessage{chat: owner, text: text, photo: photo}
		api.mu.Unlock()
		var extra map[string]any
		if photo != "" {
			extra = map[string]any{"photo": []map[string]any{{"file_id": photo, "width": 800, "height": 1200}}, "media_group_id": "test-album"}
		}
		q.message(owner, text, extra)
		current := q.screenRef(owner)
		next, _ := strconv.ParseInt(current.ID, 10, 64)
		if next <= mid {
			t.Fatal("registration prompt remained above the user's input")
		}
		visible := api.snapshot()
		if _, exists := visible[mid]; exists {
			t.Fatal("processed registration input remained in the chat")
		}
		prior, _ := strconv.ParseInt(old.ID, 10, 64)
		if _, exists := visible[prior]; exists {
			t.Fatal("previous navigation was not replaced")
		}
		if len(visible) != 1 {
			t.Fatal("registration left extra messages", len(visible))
		}
	}
	click := func(payload string) {
		t.Helper()
		ref := q.screenRef(owner)
		mid, _ := strconv.ParseInt(ref.ID, 10, 64)
		q.cardClick(api, owner, mid, payload)
	}
	currentMessage := func() visibleMessage {
		ref := q.screenRef(owner)
		mid, _ := strconv.ParseInt(ref.ID, 10, 64)
		return api.snapshot()[mid]
	}
	checkCTA := func(payload string) {
		t.Helper()
		for _, row := range currentMessage().rows {
			for _, btn := range row {
				if btn.Data == payload {
					if len(row) != 1 || btn.Style != "success" {
						t.Fatal("continuation must be green and occupy a whole row", row)
					}
					return
				}
			}
		}
		t.Fatal("missing continuation", payload)
	}
	input("Анна", "")
	if q.state(owner).DraftName != "Анна" {
		t.Fatal("name lost during cleanup")
	}
	input("не возраст", "")
	if q.state(owner).Step != "age" {
		t.Fatal("validation did not stay on age")
	}
	input("21", "")
	click("gender:female")
	click("who:all")
	input("МГУ", "")
	var uni models.University
	q.must(q.db.Where("short_name = ?", "МГУ").First(&uni).Error)
	click(fmt.Sprintf("uni:%d", uni.ID))
	click("mode:all")
	checkCTA("interest:done")
	before := q.screenRef(owner)
	click("interest:music")
	if q.screenRef(owner).ID != before.ID {
		t.Fatal("interest toggle should edit the current screen")
	}
	checkCTA("interest:done")
	secondary := currentMessage().rows
	if len(secondary[len(secondary)-1]) != 2 {
		t.Fatal("secondary actions should be smaller than the continuation")
	}
	click("interest:done")
	click("goal:skip")
	click("bio_skip:")
	input("", "first-photo")
	input("", "second-photo")
	checkCTA("photos:done")
	before = q.screenRef(owner)
	click("photos:done")
	preview := q.screenRef(owner)
	if preview.ID == before.ID {
		t.Fatal("preview should be placed at the bottom as a fresh screen")
	}
	mid, _ := strconv.ParseInt(before.ID, 10, 64)
	if _, exists := api.snapshot()[mid]; exists {
		t.Fatal("photo collection screen remained before preview")
	}
	if currentMessage().photo != "first-photo" || !strings.Contains(currentMessage().text, "Предпросмотр анкеты") {
		t.Fatal("preview lost the primary photo or profile")
	}
	if len(q.state(owner).DraftPhotos) != 2 {
		t.Fatal("cleanup removed stored photo tokens")
	}
	checkCTA("publish:" + q.state(owner).PreviewToken)
	click("publish:" + q.state(owner).PreviewToken)
	if len(q.user(owner).ProfilePhotos()) != 2 {
		t.Fatal("publication lost photos")
	}
	// Messages outside form entry must stay in history.
	api.mu.Lock()
	q.seq = max(q.seq, int(api.next))
	kept := int64(q.seq + 1)
	api.next = kept
	api.messages[kept] = visibleMessage{chat: owner, text: "обычное сообщение"}
	api.mu.Unlock()
	q.message(owner, "обычное сообщение", nil)
	if _, exists := api.snapshot()[kept]; !exists {
		t.Fatal("cleanup touched a message outside registration")
	}
}

func TestFormInputDeletionValidatesOwnerAndToleratesDeleteRestrictions(t *testing.T) {
	q := newTGQA(t)
	for _, mid := range []string{"tg:999:1", "tg:1802:0", "tg:1802:2:3", "not-a-reference"} {
		if err := q.bot.Client.DeleteFormInputContext(t.Context(), 1802, maxbot.Body{Mid: mid}); err == nil {
			t.Fatal("accepted invalid input owner/reference", mid)
		}
	}
	api := &screenAPI{messages: map[int64]visibleMessage{}, denyDelete: true}
	server := httptest.NewServer(http.HandlerFunc(api.serve))
	defer server.Close()
	q.bot.Client.BaseURL, q.bot.Client.HTTP = server.URL, server.Client()
	q.message(1802, "/start", nil)
	q.message(1802, "Анна", nil)
	if q.state(1802).DraftName != "Анна" || q.state(1802).Step != "age" {
		t.Fatal("cosmetic deletion failure rejected a saved answer")
	}
}
