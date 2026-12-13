package maxbot

import (
	"encoding/json"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
)

// Short-lived view state serializes photo navigation with queued verdict edits.
// It is never stored in the DB and contains no match or contact history.
type cardView struct {
	Message Message
	Rows    [][]Button
	Touched time.Time
}

var cardViewLocks [128]sync.Mutex
var cardViewsMu sync.Mutex
var cardViews = map[string]cardView{}

func cardKey(channel, mid string) string { return channel + ":" + mid }
func cardLock(key string) *sync.Mutex {
	var h uint64
	for _, c := range key {
		h = h*31 + uint64(c)
	}
	return &cardViewLocks[h%uint64(len(cardViewLocks))]
}
func cachedCard(key string) (cardView, bool) {
	cardViewsMu.Lock()
	defer cardViewsMu.Unlock()
	v, ok := cardViews[key]
	if ok && time.Since(v.Touched) > 2*time.Hour {
		delete(cardViews, key)
		return cardView{}, false
	}
	return v, ok
}
func cacheCard(key string, v cardView) {
	cardViewsMu.Lock()
	defer cardViewsMu.Unlock()
	if len(cardViews) >= 2000 {
		oldKey := ""
		var oldest time.Time
		for k, v := range cardViews {
			if oldKey == "" || v.Touched.Before(oldest) {
				oldKey = k
				oldest = v.Touched
			}
		}
		delete(cardViews, oldKey)
	}
	v.Touched = time.Now()
	cardViews[key] = v
}
func MessageHasPhoto(message Message) bool {
	for _, a := range message.Body.Attachments {
		if a.Type == "image" {
			return true
		}
	}
	return false
}
func withPhoto(message Message, photo map[string]string) Message {
	out := []Attachment{}
	for _, a := range message.Body.Attachments {
		if a.Type != "image" && a.Type != "inline_keyboard" {
			out = append(out, a)
		}
	}
	raw, _ := json.Marshal(photo)
	message.Body.Attachments = append(out, Attachment{Type: "image", Payload: raw})
	return message
}
func (b *Bot) editCardUpdate(update buttonUpdate) error {
	key := cardKey(b.channel(), update.Message.Body.Mid)
	lock := cardLock(key)
	lock.Lock()
	defer lock.Unlock()
	message := update.Message
	rows := update.Rows
	if cached, ok := cachedCard(key); ok {
		// Use the photo actually visible now, while the queued task supplies the base caption.
		if MessageHasPhoto(cached.Message) {
			for _, a := range cached.Message.Body.Attachments {
				if a.Type == "image" {
					var p map[string]string
					_ = json.Unmarshal(a.Payload, &p)
					message = withPhoto(message, p)
					break
				}
			}
		}
		if gallery := GalleryRows(cached.Rows); len(gallery) > 0 {
			rows = append(gallery, withoutGallery(rows)...)
		}
	}
	var err error
	if marker, ok := b.transport().(cardEditor); ok && update.Verdict != "" {
		err = marker.MarkCardContext(b.context(), message, rows, update.Verdict)
	} else if editor, ok := b.transport().(buttonEditor); ok {
		err = editor.EditButtonsContext(b.context(), message, rows)
	}
	if err != nil {
		return err
	}
	if update.Verdict != "" {
		annotated := message.Body.Text + "\n\nТвоя оценка: " + update.Verdict
		if b.channel() == "telegram" && (message.Body.Text == "" || (MessageHasPhoto(message) && len(utf16.Encode([]rune(annotated))) > 1024)) {
			rows = append([][]Button{{CallbackButton(update.Verdict, "rated:done")}}, rows...)
		} else {
			message.Body.Text = annotated
		}
	}
	cacheCard(key, cardView{Message: message, Rows: rows})
	return nil
}
func reactionRows(rows [][]Button) bool {
	for _, row := range rows {
		for _, button := range row {
			for _, p := range []string{"like:", "skip:", "like_back:", "skip_in:"} {
				if strings.HasPrefix(button.Payload, p) {
					return true
				}
			}
		}
	}
	return false
}
