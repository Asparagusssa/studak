package maxbot

import (
	"encoding/json"
	"errors"
	"fmt"
	"gorm.io/gorm"
	"studak/internal/crud"
	"studak/internal/logx"
	"studak/internal/models"
)

func (b *Bot) assessmentRows(s *models.BotSession, peer uint, inbox bool) [][]Button {
	like, skip := "like", "skip"
	if inbox {
		like, skip = "like_back", "skip_in"
	}
	rows := [][]Button{{CallbackButton("❤️", fmt.Sprintf("%s:%d", like, peer)), CallbackButton("👎", fmt.Sprintf("%s:%d", skip, peer))}}
	if s.UndoToken != "" && s.UndoReactionID != nil {
		rows = append(rows, []Button{CallbackButton("↩️ Вернуть предыдущую", "undo:"+s.UndoToken)})
	}
	return append(rows, []Button{blockButton(peer), reportButton(peer)}, []Button{CallbackButton("В меню", "menu:home")})
}
func (b *Bot) pendingCandidate(s *models.BotSession, owner uint, inbox bool) (*models.User, error) {
	if s.FeedPeerID != nil && s.FeedInbox == inbox {
		user, err := crud.AssessmentCandidate(b.DB, owner, *s.FeedPeerID, inbox, true)
		if err == nil {
			return user, nil
		}
		if !errors.Is(err, crud.ErrNoProfiles) && !errors.Is(err, crud.ErrNotFound) {
			return nil, err
		}
		s.FeedPeerID = nil
		if err := b.DB.Model(s).Update("feed_peer_id", nil).Error; err != nil {
			return nil, err
		}
	}
	if inbox {
		return crud.NextIncomingLike(b.DB, owner)
	}
	return crud.GetNextProfile(b.DB, owner)
}
func (b *Bot) sendAssessment(s *models.BotSession, peer *models.User, inbox bool) error {
	intro := ""
	if inbox {
		intro = "💌 Ты понравился этому человеку"
	}
	rows := addGallery(b.assessmentRows(s, peer.ID, inbox), fmt.Sprint(peer.ID), 0, len(peer.ProfilePhotos()))
	text := withIntro(intro, formatProfile(peer))
	if me, err := b.appUser(s); err == nil {
		if common := commonInterests(me.Interests, peer.Interests); common != "" {
			text += "\n\nОбщие интересы: " + common
		}
	}
	photo := b.photoPayload(peer)
	var message Message
	if native, ok := b.transport().(ScreenMessenger); ok {
		ref, err := native.UpdateScreenContext(b.context(), s.ExternalID, ScreenReference{}, text, rows, photo)
		var failure PhotoError
		if errors.As(err, &failure) && failure.PhotoUnavailable() {
			photo = nil
			text += "\n\nФото пока недоступно."
			ref, err = native.UpdateScreenContext(b.context(), s.ExternalID, ScreenReference{}, text, rows, nil)
		}
		if err != nil {
			return err
		}
		message = Message{Recipient: Recipient{ChatID: s.ExternalID, ChatType: "dialog"}, Body: Body{Mid: ref.ID, Text: text}}
		if b.channel() == "telegram" {
			mid := ref.ID
			if ref.ExtraID != "" {
				mid = ref.ExtraID
				photo = nil
			}
			message.Body.Mid = fmt.Sprintf("tg:%d:%s", s.ExternalID, mid)
		}
		if len(photo) > 0 {
			raw, _ := json.Marshal(photo)
			message.Body.Attachments = []Attachment{{Type: "image", Payload: raw}}
		}
	} else if err := b.sendProfile(s.ExternalID, peer, intro, rows); err != nil {
		return err
	}
	if message.Body.Mid != "" {
		currentRows := rows
		if b.channel() == "telegram" && !MessageHasPhoto(message) {
			currentRows = withoutGallery(rows)
		}
		encoded, _ := json.Marshal(map[string]any{"buttons": currentRows})
		message.Body.Attachments = append(message.Body.Attachments, Attachment{Type: "inline_keyboard", Payload: encoded})
	}
	// Old unassessed copies retain their content but no longer offer a second vote.
	if s.FeedMessage != "" {
		var old Message
		if json.Unmarshal([]byte(s.FeedMessage), &old) == nil && old.Body.Mid != "" && old.Body.Mid != message.Body.Mid {
			if editor, ok := b.transport().(buttonEditor); ok {
				if err := editor.EditButtonsContext(b.context(), old, [][]Button{{CallbackButton("Просмотр продолжен ниже ↓", "rated:done")}}); err != nil {
					logx.Error("old assessment controls could not be retired", err)
				}
			}
		}
	}
	raw, _ := json.Marshal(message)
	s.FeedPeerID = &peer.ID
	s.FeedInbox = inbox
	s.FeedMessage = string(raw)
	return b.DB.Model(s).Select("feed_peer_id", "feed_inbox", "feed_message").Updates(s).Error
}

func (b *Bot) recordReaction(s *models.BotSession, owner, peer uint, like, inbox bool, receipt, data string) (*crud.LikeResult, error) {
	var result *crud.LikeResult
	err := b.DB.Transaction(func(tx *gorm.DB) error {
		var err error
		result, err = crud.ReactToCard(tx, owner, peer, like, inbox, receipt, data)
		if err != nil {
			return err
		}
		s.UndoReactionID = nil
		s.UndoToken = ""
		s.UndoMessage = ""
		s.UndoInbox = false
		if !like {
			token, err := newActionToken()
			if err != nil {
				return err
			}
			s.UndoToken = token
			s.UndoReactionID = &result.Like.ID
			s.UndoInbox = inbox
			if b.callbackMessage != nil {
				raw, _ := json.Marshal(b.callbackMessage)
				s.UndoMessage = string(raw)
			} else {
				s.UndoMessage = s.FeedMessage
			}
		}
		if s.FeedPeerID != nil && *s.FeedPeerID == peer {
			s.FeedPeerID = nil
			s.FeedMessage = ""
		}
		return tx.Model(s).Select("feed_peer_id", "feed_message", "undo_reaction_id", "undo_token", "undo_inbox", "undo_message").Updates(s).Error
	})
	return result, err
}
func (b *Bot) undoSkip(s *models.BotSession, token string) error {
	if blocked, err := b.datingBlocked(s.ExternalID); blocked || err != nil {
		return err
	}
	me, err := b.appUser(s)
	if errors.Is(err, crud.ErrNotFound) {
		b.confirm("Сначала создай анкету")
		return b.onStart(s.ExternalID, "")
	}
	if err != nil {
		return err
	}
	data := ""
	if s.UndoMessage != "" {
		var message Message
		if json.Unmarshal([]byte(s.UndoMessage), &message) == nil && message.Body.Mid != "" {
			raw, _ := json.Marshal(buttonUpdate{Message: message, Verdict: "↩️ Пропуск отменён", Rows: [][]Button{{CallbackButton("Просмотр продолжен ниже ↓", "rated:done")}}})
			data = string(raw)
		}
	}
	saved, err := crud.UndoSkip(b.DB, me.ID, s.ID, token, data)
	if errors.Is(err, crud.ErrNotFound) || errors.Is(err, crud.ErrNoProfiles) {
		b.deliverKey(crud.UndoNotificationKey(b.channel(), me.ID, token))
		b.confirm("Этот пропуск уже нельзя отменить")
		return nil
	}
	if errors.Is(err, crud.ErrProfilePaused) {
		b.confirm("Сначала верни анкету в поиск")
		return b.pausedMenu(s.ExternalID)
	}
	if errors.Is(err, crud.ErrContactRequired) {
		return b.handleContact(s, "edit")
	}
	if err != nil {
		return err
	}
	// Preserve the still-unrated current card's reference so it can be retired.
	saved.FeedMessage = s.FeedMessage
	*s = *saved
	b.confirm("Пропуск отменён")
	if data != "" {
		b.deliverKey(crud.UndoNotificationKey(b.channel(), me.ID, token))
	}
	if s.FeedInbox {
		return b.showIncoming(s)
	}
	return b.showNext(s)
}

func withUndo(s *models.BotSession, rows [][]Button) [][]Button {
	if s.UndoToken != "" && s.UndoReactionID != nil {
		return append([][]Button{{CallbackButton("↩️ Вернуть предыдущую", "undo:"+s.UndoToken)}}, rows...)
	}
	return rows
}
