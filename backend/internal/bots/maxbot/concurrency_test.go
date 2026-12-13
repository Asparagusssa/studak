package maxbot

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
)

type statelessMessenger struct{}

func (statelessMessenger) SendContext(context.Context, int64, string, [][]Button) error { return nil }
func (statelessMessenger) SendPhotoContext(context.Context, int64, string, [][]Button, map[string]string) error {
	return nil
}
func (statelessMessenger) AnswerCallbackContext(context.Context, string, string) error { return nil }
func TestConcurrentUsersDoNotShareCallbackContext(t *testing.T) {
	db, err := testDB(filepath.Join(t.TempDir(), "concurrent.db"))
	if err != nil {
		t.Fatal(err)
	}
	pool, _ := db.DB()
	pool.SetMaxOpenConns(1)
	bot := &Bot{DB: db, Messenger: statelessMessenger{}}
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := range 8 {
		wg.Go(func() {
			id := int64(1000 + i)
			errs <- bot.HandleUpdate(Update{UpdateType: "message_callback", Callback: &Callback{User: User{UserID: id}, CallbackID: fmt.Sprint(id), Payload: "menu:home"}, Message: &Message{Recipient: Recipient{ChatType: "dialog"}, Body: Body{Mid: fmt.Sprint(id)}}})
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if bot.callbackMessage != nil {
		t.Fatal("request callback context leaked into shared bot")
	}
}
