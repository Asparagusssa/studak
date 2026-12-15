package maxbot

import (
	"errors"
	"fmt"

	"studak/internal/logx"
	"studak/internal/models"
)

func (b *Bot) beginPhoto(s *models.BotSession, step string) error {
	s.Step = step
	if step == stepEditPhoto {
		s.DraftPhotos = []models.ProfilePhoto{}
		s.DraftPhoto = ""
		s.PhotoIndex = 0
	}
	if err := b.saveSession(s); err != nil {
		return err
	}
	return b.askPhoto(s, "")
}

func (b *Bot) askPhoto(s *models.BotSession, intro string) error {
	if s.Step == stepEditPhoto {
		photos := draftPhotos(s)
		rows := [][]Button{}
		var photo map[string]string
		text := "Пришли новый набор от 1 до 5 фотографий — по одной или альбомом. Затем нажми «Готово».\nПервое фото в наборе станет основным. Все текущие фото будут заменены вместе, после подтверждения."
		if len(photos) > 0 {
			rows = append(rows, []Button{CallbackButton(fmt.Sprintf("Готово · заменить на %d фото", len(photos)), "photos:done")})
			rows = append(rows, []Button{CallbackButton("Загрузить набор заново", "photos:restart")})
			rows = addGallery(rows, "draft", 0, len(photos))
			photo = photoMap(photos[0])
			text = fmt.Sprintf("Новый набор: %d/5 фото. Можно прислать ещё или нажать «Готово».\nПервое фото станет основным. Текущий набор пока не изменён.", len(photos))
		}
		rows = append(rows, []Button{CallbackButton("Отмена · оставить текущие фото", "photos:cancel")})
		return b.sendScreen(s.ExternalID, withIntro(intro, text), rows, photo)
	}
	if b.channel() == channelMax {
		if _, valid := models.NormalizeMaxContact(s.DraftContact); !valid {
			return b.beginRegistrationContact(s, intro)
		}
	}
	photos := draftPhotos(s)
	rows := [][]Button{}
	text := "Добавь от 1 до 5 фотографий. Первое фото обязательно для публикации. Можно присылать по одному или альбомом, затем нажать «Готово»."
	var photo map[string]string
	if len(photos) > 0 {
		rows = append(rows, []Button{CallbackButton("Готово · "+fmt.Sprint(len(photos))+" фото", "photos:done")})
		rows = append(rows, []Button{CallbackButton("Загрузить набор заново", "photos:restart")})
		rows = addGallery(rows, "draft", 0, len(photos))
		photo = photoMap(photos[0])
		text = fmt.Sprintf("Добавлено фото: %d/5. Пришли ещё или нажми «Готово». Первое фото будет основным.", len(photos))
	}
	rows = wizardButtons(stepPhoto, rows)
	step := 10
	if b.channel() == channelMax {
		step = 11
	}
	return b.sendScreen(s.ExternalID, withIntro(intro, b.onboardingPrompt(step, text)), rows, photo)
}

func (b *Bot) sendOwn(s *models.BotSession, user *models.User, intro string) error {
	s.PhotoIndex = 0
	if err := b.DB.Model(s).Update("photo_index", 0).Error; err != nil {
		return err
	}
	if user.Paused {
		intro += "\nАнкета на паузе"
	}
	rows := [][]Button{
		{CallbackButton("📷 Фото", "photo:edit"), CallbackButton("Изменить анкету", "edit:home")},
	}
	if b.channel() == channelMax {
		rows = append(rows, []Button{CallbackButton("Контакт для связи", "contact:edit")})
		if user.MaxContact != "" {
			intro += "\nТвой контакт для связи: " + user.MaxContact
		}
	} else if user.TelegramUsername != "" {
		intro += "\nТвой контакт Telegram: @" + user.TelegramUsername
	} else {
		intro += "\nUsername Telegram не указан: после мэтча будет доступна ссылка на профиль."
	}
	rows = append(rows, []Button{verificationEntry(user)}, []Button{CallbackButton("В меню", "menu:home")})
	return b.sendProfileScreen(s.ExternalID, user, intro, rows)
}

func (b *Bot) sendProfileScreen(recipient int64, user *models.User, intro string, keyboard [][]Button) error {
	text := withIntro(intro, formatProfile(user))
	key := "draft"
	if user.ID != 0 {
		key = fmt.Sprint(user.ID)
		if viewer, err := b.lookupUser(recipient); err == nil && viewer.ID == user.ID {
			key = "own"
		} else if b.isAdmin(recipient) {
			key = "admin_" + fmt.Sprint(user.ID)
		}
	}
	keyboard = addGallery(keyboard, key, 0, len(user.ProfilePhotos()))
	err := b.sendScreen(recipient, text, keyboard, b.photoPayload(user))
	var failure PhotoError
	if errors.As(err, &failure) && failure.PhotoUnavailable() {
		return b.sendScreen(recipient, text+"\n\nФото пока недоступно.", keyboard, nil)
	}
	return err
}

func (b *Bot) sendProfile(recipient int64, user *models.User, intro string, keyboard [][]Button) error {
	text := withIntro(intro, formatProfile(user))
	photo := b.photoPayload(user)
	if len(photo) == 0 {
		return b.sendHistory(recipient, text, keyboard)
	}

	if err := b.transport().SendPhotoContext(b.context(), recipient, text, keyboard, photo); err != nil {
		logx.Error("MAX profile photo send failed", err)
		var failure PhotoError
		if errors.As(err, &failure) && failure.PhotoUnavailable() {
			return b.sendHistory(recipient, text+"\n\nФото пока недоступно.", keyboard)
		}
		return err
	}
	return nil
}
