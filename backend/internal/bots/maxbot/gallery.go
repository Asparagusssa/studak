package maxbot

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"gorm.io/gorm"
	"sort"
	"strconv"
	"strings"
	"studak/internal/crud"
	"studak/internal/models"
)

type galleryEditor interface {
	EditGalleryContext(context.Context, Message, [][]Button, map[string]string) error
}

func photoMap(p models.ProfilePhoto) map[string]string {
	if p.Token != "" {
		return map[string]string{"token": p.Token}
	}
	if p.URL != "" {
		return map[string]string{"url": p.URL}
	}
	return nil
}
func draftPhotos(s *models.BotSession) []models.ProfilePhoto {
	if len(s.DraftPhotos) > 0 {
		return append([]models.ProfilePhoto{}, s.DraftPhotos...)
	}
	if s.DraftPhoto != "" {
		return []models.ProfilePhoto{{Token: s.DraftPhoto}}
	}
	return nil
}
func GalleryRow(key string, index, count int) []Button {
	if count < 2 {
		return nil
	}
	return []Button{CallbackButton("‹", fmt.Sprintf("gallery:%s:%d", key, (index+count-1)%count)), CallbackButton(fmt.Sprintf("📷 %d/%d", index+1, count), "rated:done"), CallbackButton("›", fmt.Sprintf("gallery:%s:%d", key, (index+1)%count))}
}

// GalleryRows extracts only photo navigation, preserving reaction controls separately.
func GalleryRows(rows [][]Button) [][]Button {
	out := [][]Button{}
	for _, row := range rows {
		for _, button := range row {
			if strings.HasPrefix(button.Payload, "gallery:") {
				out = append(out, row)
				break
			}
		}
	}
	return out
}
func withoutGallery(rows [][]Button) [][]Button {
	out := [][]Button{}
	for _, row := range rows {
		gallery := false
		for _, button := range row {
			if strings.HasPrefix(button.Payload, "gallery:") {
				gallery = true
			}
		}
		if !gallery {
			out = append(out, row)
		}
	}
	return out
}
func messageRows(message *Message) [][]Button {
	if message == nil {
		return nil
	}
	for _, a := range message.Body.Attachments {
		if a.Type == "inline_keyboard" {
			var payload struct {
				Buttons [][]Button `json:"buttons"`
			}
			if json.Unmarshal(a.Payload, &payload) == nil {
				return payload.Buttons
			}
		}
	}
	return nil
}
func addGallery(rows [][]Button, key string, index, count int) [][]Button {
	row := GalleryRow(key, index, count)
	if len(row) == 0 {
		return withoutGallery(rows)
	}
	return append([][]Button{row}, withoutGallery(rows)...)
}
func (b *Bot) gallery(s *models.BotSession, arg string) error {
	key, page, _ := strings.Cut(arg, ":")
	index, err := strconv.Atoi(page)
	if err != nil || index < 0 || index >= crud.MaxProfilePhotos {
		return nil
	}
	if b.callbackMessage == nil || b.callbackMessage.Body.Mid == "" {
		return nil
	}
	if !MessageHasPhoto(*b.callbackMessage) {
		b.confirm("Фотография пока недоступна")
		return nil
	}
	var photos []models.ProfilePhoto
	switch key {
	case "draft":
		if s.Step != stepPhoto && s.Step != stepPreview && s.Step != stepEditPhoto {
			return b.resume(s, staleButtonText)
		}
		photos = draftPhotos(s)
	case "own":
		user, err := b.appUser(s)
		if err != nil {
			return err
		}
		photos = user.ProfilePhotos()
	default:
		if strings.HasPrefix(key, "admin_") {
			if !b.isAdmin(s.ExternalID) {
				return nil
			}
			id, ok := userIDArg(strings.TrimPrefix(key, "admin_"))
			if !ok {
				return nil
			}
			peer, err := crud.GetUser(b.DB, id)
			if errors.Is(err, crud.ErrNotFound) {
				b.confirm("Анкета удалена")
				return nil
			}
			if err != nil {
				return err
			}
			if peer.Platform() != b.channel() {
				return nil
			}
			photos = peer.ProfilePhotos()
			break
		}
		peerID, ok := userIDArg(key)
		if !ok {
			return nil
		}
		me, err := b.appUser(s)
		if errors.Is(err, crud.ErrNotFound) {
			return b.onStart(s.ExternalID, "")
		}
		if err != nil {
			return err
		}
		peer, err := crud.GetUser(b.DB, peerID)
		if errors.Is(err, crud.ErrNotFound) {
			b.confirm("Фотографии анкеты больше недоступны")
			return nil
		}
		if err != nil {
			return err
		}
		if peer.Platform() != b.channel() || peer.Banned || !crud.StudentPoolPairAllowed(me, peer) {
			b.confirm("Фотографии недоступны")
			return nil
		}
		blocked, err := crud.IsPairBlocked(b.DB, me.ID, peerID)
		if err != nil {
			return err
		}
		if blocked {
			b.confirm("Анкета заблокирована")
			return nil
		}
		photos = peer.ProfilePhotos()
	}
	if index >= len(photos) {
		b.confirm("Набор фотографий изменился. Открой анкету заново.")
		return nil
	}
	message := *b.callbackMessage
	rows := messageRows(&message)
	peerCard := key != "own" && key != "draft" && !strings.HasPrefix(key, "admin_")
	if peerCard {
		if !MessageHasPhoto(message) {
			b.confirm("Фотография пока недоступна")
			return nil
		}
		viewKey := cardKey(b.channel(), message.Body.Mid)
		lock := cardLock(viewKey)
		lock.Lock()
		defer lock.Unlock()
		if view, ok := cachedCard(viewKey); ok {
			message = view.Message
			rows = view.Rows
		} else if reactionRows(rows) {
			sum := sha256.Sum256([]byte(b.channel() + ":card:" + message.Body.Mid))
			var consumed int64
			if err := b.DB.Model(&models.MaxWebhookEvent{}).Where("key = ?", fmt.Sprintf("%x", sum[:])).Count(&consumed).Error; err != nil {
				return err
			}
			if consumed > 0 {
				b.confirm("Анкета уже оценена. Нажми стрелку ещё раз.")
				return nil
			}
		}
	}
	rows = addGallery(rows, key, index, len(photos))
	editor, ok := b.transport().(galleryEditor)
	if !ok {
		return nil
	}
	if err := editor.EditGalleryContext(b.context(), message, rows, photoMap(photos[index])); err != nil {
		return err
	}
	if peerCard {
		cacheCard(cardKey(b.channel(), message.Body.Mid), cardView{Message: withPhoto(message, photoMap(photos[index])), Rows: rows})
	}
	if key == "own" || key == "draft" {
		s.PhotoIndex = index
		if err := b.saveSession(s); err != nil {
			return err
		}
	}
	return nil
}

func (b *Bot) photosAction(s *models.BotSession, arg string) error {
	if s.Step != stepPhoto && s.Step != stepEditPhoto {
		return b.resume(s, staleButtonText)
	}
	if arg == "restart" {
		s.DraftPhotos = []models.ProfilePhoto{}
		s.DraftPhoto = ""
		s.PhotoIndex = 0
		if err := b.saveSession(s); err != nil {
			return err
		}
		return b.askPhoto(s, "Пришли новый набор фотографий.")
	}
	if arg == "cancel" && s.Step == stepEditPhoto {
		s.DraftPhotos = []models.ProfilePhoto{}
		s.DraftPhoto = ""
		s.Step = stepMenu
		if err := b.saveSession(s); err != nil {
			return err
		}
		user, err := b.appUser(s)
		if err != nil {
			return err
		}
		return b.sendOwn(s, user, "Текущий набор фото сохранён")
	}
	if arg != "done" {
		return b.askPhoto(s, "")
	}
	photos := draftPhotos(s)
	if len(photos) == 0 {
		return b.askPhoto(s, "Первое фото обязательно.")
	}
	if s.Step == stepPhoto {
		s.DraftPhotos = photos
		s.DraftPhoto = photos[0].Token
		return b.previewProfile(s)
	}
	for i := range photos {
		photos[i].Order = 0
	}
	user, err := b.appUser(s)
	if err != nil {
		return err
	}
	err = b.DB.Transaction(func(tx *gorm.DB) error {
		updated, err := crud.UpdateUser(tx, user.ID, crud.UpdateUserInput{Photos: &photos})
		if err != nil {
			return err
		}
		user = updated
		s.DraftPhotos = []models.ProfilePhoto{}
		s.DraftPhoto = ""
		s.PhotoIndex = 0
		s.Step = stepMenu
		current := *b
		current.DB = tx
		return current.saveSession(s)
	})
	if err != nil {
		return err
	}
	b.confirm("Набор фотографий обновлён")
	return b.sendOwn(s, user, "Набор фотографий обновлён. Первое фото — основное.")
}

func (b *Bot) receivePhotos(s *models.BotSession, body Body) error {
	photos := []models.ProfilePhoto{}
	for _, a := range body.Attachments {
		if a.Type != "image" {
			return b.askPhoto(s, "Здесь нужны фотографии, отправленные как изображения.")
		}
		var p models.ProfilePhoto
		if json.Unmarshal(a.Payload, &p) != nil || p.Token == "" || len(p.Token) > 4096 {
			return b.askPhoto(s, "Не удалось прочитать фото. Пришли изображение через галерею.")
		}
		order := int64(0)
		if b.channel() == "telegram" {
			var chat int64
			_, _ = fmt.Sscanf(body.Mid, "tg:%d:%d", &chat, &order)
		}
		photos = append(photos, models.ProfilePhoto{Token: p.Token, Order: order})
	}
	if len(photos) == 0 {
		return b.askPhoto(s, "Добавь фото через галерею.")
	}
	if s.Step == stepPhoto {
		if b.channel() == channelMax {
			if _, valid := models.NormalizeMaxContact(s.DraftContact); !valid {
				return b.beginRegistrationContact(s, "")
			}
		}
		existing := draftPhotos(s)
		combined, err := mergePhotos(existing, photos)
		if err != nil {
			return b.askPhoto(s, "Можно добавить не больше пяти фотографий. Лишние фото не сохранены.")
		}
		s.DraftPhotos = combined
		s.DraftPhoto = combined[0].Token
		s.PhotoIndex = len(combined) - 1
		if err := b.saveSession(s); err != nil {
			return err
		}
		return b.askPhoto(s, "")
	}
	existing := draftPhotos(s)
	combined, err := mergePhotos(existing, photos)
	if err != nil {
		return b.askPhoto(s, "Можно загрузить не больше пяти фотографий. Лишние фото не сохранены.")
	}
	s.DraftPhotos = combined
	s.DraftPhoto = combined[0].Token
	s.PhotoIndex = len(combined) - 1
	if err := b.saveSession(s); err != nil {
		return err
	}
	return b.askPhoto(s, "")
}

func mergePhotos(existing, added []models.ProfilePhoto) ([]models.ProfilePhoto, error) {
	out := append([]models.ProfilePhoto{}, existing...)
	seen := map[string]bool{}
	for _, p := range out {
		seen[p.Token+"\x00"+p.URL] = true
	}
	for _, p := range added {
		key := p.Token + "\x00" + p.URL
		if !seen[key] {
			seen[key] = true
			out = append(out, p)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Order == 0 || out[j].Order == 0 {
			return out[i].Order == 0 && out[j].Order != 0
		}
		return out[i].Order < out[j].Order
	})
	if len(out) > crud.MaxProfilePhotos {
		return nil, crud.ErrInvalidInput
	}
	return out, nil
}
