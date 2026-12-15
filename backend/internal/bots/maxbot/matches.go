package maxbot

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"studak/internal/crud"
	"studak/internal/logx"
	"studak/internal/models"
)

func (b *Bot) showIncoming(s *models.BotSession) error {
	if blocked, err := b.datingBlocked(s.ExternalID); blocked || err != nil {
		return err
	}
	user, err := b.appUser(s)
	if errors.Is(err, crud.ErrNotFound) {
		return b.onStart(s.ExternalID, "")
	}
	if err != nil {
		return err
	}
	if err := b.leaveWrite(s); err != nil {
		return err
	}

	from, err := b.pendingCandidate(s, user.ID, true)
	if errors.Is(err, crud.ErrContactRequired) {
		return b.handleContact(s, "edit")
	}
	if errors.Is(err, crud.ErrProfilePaused) {
		return b.pausedMenu(s.ExternalID)
	}
	if errors.Is(err, crud.ErrNoProfiles) {
		return b.send(s.ExternalID, "Новых лайков пока нет. Здесь появятся анкеты тех, кому ты понравишься 💌", withUndo(s, [][]Button{
			{CallbackButton("Смотреть анкеты", "menu:feed"), CallbackButton("В меню", "menu:home")},
		}))
	}
	if err != nil {
		return err
	}
	return b.sendAssessment(s, from, true)
}

func (b *Bot) react(s *models.BotSession, rawID string, like, inbox bool) error {
	if blocked, err := b.datingBlocked(s.ExternalID); blocked || err != nil {
		return err
	}
	next := b.showNext
	if inbox {
		next = b.showIncoming
	}
	me, err := b.appUser(s)
	if errors.Is(err, crud.ErrNotFound) {
		return b.onStart(s.ExternalID, "")
	}
	if err != nil {
		return err
	}
	peerID, ok := userIDArg(rawID)
	if !ok || peerID == me.ID {
		return next(s)
	}
	// Old feed buttons must not leave the bot drafting a message.
	if err := b.leaveWrite(s); err != nil {
		return err
	}
	receipt, data := "", ""
	if b.callbackMessage != nil && b.callbackMessage.Body.Mid != "" {
		sum := sha256.Sum256([]byte(b.channel() + ":card:" + b.callbackMessage.Body.Mid))
		receipt = hex.EncodeToString(sum[:])
		verdict := "👎 Пропущено"
		if like {
			verdict = "❤️ Нравится"
		}
		raw, _ := json.Marshal(buttonUpdate{Verdict: verdict, Message: *b.callbackMessage, Rows: append(GalleryRows(messageRows(b.callbackMessage)), []Button{blockButton(peerID), reportButton(peerID)}, []Button{CallbackButton("В меню", "menu:home")})})
		data = string(raw)
	}
	res, err := b.recordReaction(s, me.ID, peerID, like, inbox, receipt, data)
	if errors.Is(err, crud.ErrCardProcessed) {
		b.confirm("Эта анкета уже оценена")
		b.deliverKey("buttons:" + receipt)
		return nil
	}
	if errors.Is(err, crud.ErrContactRequired) {
		return b.handleContact(s, "edit")
	}
	if errors.Is(err, crud.ErrProfilePaused) {
		return b.pausedMenu(s.ExternalID)
	}
	if errors.Is(err, crud.ErrNotFound) || errors.Is(err, crud.ErrAlreadyExists) {
		return next(s)
	}
	if err != nil {
		return err
	}
	if like {
		b.confirm("Лайк отправлен")
	} else {
		b.confirm("Анкета пропущена")
	}
	if receipt != "" {
		b.deliverKey("buttons:" + receipt)
	}
	if !res.NewLike {
		return next(s)
	}

	peer, err := crud.GetUser(b.DB, peerID)
	if errors.Is(err, crud.ErrNotFound) {
		return next(s)
	}
	if err != nil {
		return err
	}
	if res.NewMatch {
		if err := b.deliverPendingMatch(me.ID, peer.ID); err != nil {
			logx.Error("mutuality delivery pending", err)
		}
		return nil
	}

	b.deliverKey(fmt.Sprintf("like:%d", res.Like.ID))
	return next(s)
}

func (b *Bot) sendMatch(viewer int64, peer *models.User) error {
	return b.sendHistory(viewer, withIntro("Симпатия взаимна! 💛", b.matchText(peer)), b.matchKeyboard(peer))
}

func (b *Bot) matchText(peer *models.User) string {
	text := fmt.Sprintf("Твой мэтч — %s, %d.", peer.Name, peer.Age)
	contact, _, _ := b.contactDetails(peer)
	return text + "\n\n" + contact
}

func (b *Bot) matchKeyboard(peer *models.User) [][]Button {
	var rows [][]Button
	if _, label, link := b.contactDetails(peer); link != "" {
		rows = append(rows, []Button{{Type: "link", Text: label, URL: link}})
	}
	return append(rows, []Button{CallbackButton("Смотреть дальше", "menu:feed")}, []Button{blockButton(peer.ID), reportButton(peer.ID)}, []Button{CallbackButton("В меню", "menu:home")})
}

// Old history buttons explain where to find contacts without recreating a match.
func (b *Bot) showMatches(s *models.BotSession, _ int) error {
	if blocked, err := b.datingBlocked(s.ExternalID); blocked || err != nil {
		return err
	}
	if err := b.leaveWrite(s); err != nil {
		return err
	}
	return b.send(s.ExternalID, "Мэтчи больше не сохраняются. Контакт остаётся только в сообщении о взаимной симпатии в этой переписке.", menuKeyboard())
}
func (b *Bot) showMatch(s *models.BotSession, _ string) error { return b.showMatches(s, 0) }

func userIDArg(value string) (uint, bool) {
	id, err := strconv.ParseUint(value, 10, 32)
	return uint(id), err == nil && id > 0
}
