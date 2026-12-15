package maxbot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"studak/internal/bots/outbound"
	"studak/internal/crud"
	"studak/internal/logx"
	"studak/internal/models"
	"sync"
	"time"
)

type deliveryError interface {
	RetryAfter() time.Duration
	Permanent() bool
}
type buttonEditor interface {
	EditButtonsContext(context.Context, Message, [][]Button) error
}
type cardEditor interface {
	MarkCardContext(context.Context, Message, [][]Button, string) error
}
type buttonUpdate struct {
	Verdict string
	Message Message
	Rows    [][]Button
}

func (b *Bot) deliverPendingMatch(a, c uint) error {
	return crud.DeliverPendingMatch(b.DB, a, c, func(recipient, peer *models.User) error {
		_, id, channel := b.destination(recipient)
		if id <= 0 || channel != b.channel() {
			return crud.ErrNotFound
		}
		return b.sendMatch(id, peer)
	})
}
func (b *Bot) deliverNotification(job *models.Notification) error {
	recipient, peer, err := crud.NotificationUsers(b.DB, job)
	if errors.Is(err, crud.ErrNotFound) {
		return crud.DiscardNotification(b.DB, job)
	}
	if err == nil {
		_, id, _ := b.destination(recipient)
		switch job.Kind {
		case "match":
			err = b.sendMatch(id, peer)
		case "like":
			var count int64
			count, err = crud.IncomingLikeCount(b.DB, recipient.ID)
			if err == nil && count == 0 {
				return crud.DiscardNotification(b.DB, job)
			}
			if err == nil {
				err = b.sendHistory(id, fmt.Sprintf("У тебя %d %s 💌\nПосмотри входящие анкеты и реши, взаимно ли это.", count, likeWord(count)), [][]Button{{CallbackButton("Посмотреть лайки", "menu:incoming")}})
			}
		case "launch":
			err = b.sendHistory(id, "Студак запущен! 🎓\nЗнакомства уже открыты. Загляни в ленту — там ждут анкеты студентов.", [][]Button{{CallbackButton("Смотреть анкеты", "menu:feed")}})
		case "buttons":
			_, ok := b.transport().(buttonEditor)
			if !ok {
				return crud.DiscardNotification(b.DB, job)
			}
			var update buttonUpdate
			if err = json.Unmarshal([]byte(job.Data), &update); err == nil {
				err = b.editCardUpdate(update)
			}
		default:
			err = fmt.Errorf("unsupported notification kind")
		}
	}
	if err == nil {
		return crud.AckNotification(b.DB, job)
	}
	var failure deliveryError
	delay := time.Duration(0)
	permanent := false
	if errors.As(err, &failure) {
		delay = failure.RetryAfter()
		permanent = failure.Permanent()
	}
	if retryErr := crud.RetryNotification(b.DB, job, delay, permanent); retryErr != nil {
		return retryErr
	}
	log.Printf("notifications: deferred kind=%s attempts=%d retry_after=%s permanent=%t error=%v", job.Kind, job.Attempts, delay, permanent, err)
	return nil
}
func (b *Bot) deliverKey(key string) {
	job, err := crud.ClaimNotificationKey(b.DB, b.channel(), key)
	if errors.Is(err, crud.ErrNotFound) {
		return
	}
	if err != nil {
		logx.Error("notification claim failed", err)
		return
	}
	if err := b.deliverNotification(job); err != nil {
		logx.Error("notification acknowledgement failed", err)
	}
}

func RunMatchDelivery(ctx context.Context, bots ...*Bot) {
	var workers sync.WaitGroup
	for _, bot := range bots {
		if bot != nil {
			workers.Go(func() { runNotificationWorker(ctx, bot) })
		}
	}
	workers.Wait()
}
func runNotificationWorker(ctx context.Context, bot *Bot) {
	for ctx.Err() == nil {
		work, cancel := context.WithTimeout(ctx, 25*time.Second)
		current := *bot
		current.ctx = work
		current.DB = bot.DB.WithContext(work)
		job, err := crud.ClaimNextNotification(current.DB, current.channel())
		if err == nil {
			if err := current.deliverNotification(job); err != nil && ctx.Err() == nil {
				logx.Error("notification acknowledgement failed", err)
			}
		}
		cancel()
		if err != nil && !errors.Is(err, crud.ErrNotFound) && ctx.Err() == nil {
			logx.Error("notification claim failed", err)
		}
		if err != nil {
			if outbound.Wait(ctx, 2*time.Second) != nil {
				return
			}
		}
	}
}

func likeWord(n int64) string {
	if n%100 >= 11 && n%100 <= 14 {
		return "лайков"
	}
	switch n % 10 {
	case 1:
		return "лайк"
	case 2, 3, 4:
		return "лайка"
	}
	return "лайков"
}
