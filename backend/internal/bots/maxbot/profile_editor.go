package maxbot

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"studak/internal/crud"
	"studak/internal/models"
)

const stepPreview = "preview"
const stepEditUniversity = "edit_university"

func wizardButtons(step string, rows [][]Button) [][]Button {
	return append(rows, []Button{CallbackButton("← Назад", "wizard:back:"+step)})
}
func (b *Bot) wizardBack(s *models.BotSession, expected string) error {
	if s.Step != expected {
		return b.resume(s, staleButtonText)
	}
	previous := map[string]string{stepAge: stepName, stepGender: stepAge, stepWho: stepGender, stepUniversity: stepWho, stepSearchMode: stepUniversity, stepPreferred: stepSearchMode, stepInterests: stepSearchMode, stepGoal: stepInterests, stepBio: stepGoal, stepRegistrationContact: stepBio, stepPhoto: stepBio, stepPreview: stepPhoto}
	if s.Step == stepPhoto && b.channel() == channelMax {
		previous[stepPhoto] = stepRegistrationContact
	}
	if s.Step == stepInterests && s.DraftSearchMode == models.SearchModeSelected {
		previous[stepInterests] = stepPreferred
	}
	target, ok := previous[s.Step]
	if !ok {
		return b.resume(s, staleButtonText)
	}
	s.Step = target
	s.PreviewToken = ""
	if err := b.saveSession(s); err != nil {
		return err
	}
	return b.resume(s, "")
}
func (b *Bot) editProfile(s *models.BotSession, field string) error {
	if _, err := b.appUser(s); err != nil {
		return b.onStart(s.ExternalID, "")
	}
	switch field {
	case "home":
		s.Step = stepMenu
		if err := b.saveSession(s); err != nil {
			return err
		}
		return b.send(s.ExternalID, "Что изменить в анкете? Остальные поля сохранятся.", [][]Button{
			{CallbackButton("Имя", "edit:name"), CallbackButton("Возраст", "edit:age")},
			{CallbackButton("Пол", "edit:gender"), CallbackButton("Вуз / колледж", "edit:university")},
			{CallbackButton("Описание", "edit:bio"), CallbackButton("Фото", "photo:edit")},
			{CallbackButton("Интересы", "edit:interests"), CallbackButton("Цель знакомства", "edit:goal")},
			{CallbackButton("Назад к анкете", "menu:profile")},
		})
	case "interests", "goal":
		user, err := b.appUser(s)
		if err != nil {
			return err
		}
		s.DraftInterests = append([]string{}, user.Interests...)
		s.DraftGoal = user.Goal
		s.Step = "edit_" + field
		if err := b.saveSession(s); err != nil {
			return err
		}
		if field == "interests" {
			return b.askInterests(s, "")
		}
		return b.askGoal(s)
	case "name", "age", "gender", "university", "bio":
		s.Step = "edit_" + field
		if err := b.saveSession(s); err != nil {
			return err
		}
		return b.editPrompt(s, "")
	}
	return b.editProfile(s, "home")
}
func (b *Bot) editPrompt(s *models.BotSession, intro string) error {
	if s.Step == "edit_interests" {
		return b.askInterests(s, intro)
	}
	if s.Step == "edit_goal" {
		return b.askGoal(s)
	}
	rows := [][]Button{{CallbackButton("← Назад", "edit:home")}}
	text := ""
	switch s.Step {
	case "edit_name":
		text = "Какое имя указать? До 100 символов."
	case "edit_age":
		text = fmt.Sprintf("Укажи возраст числом от %d до %d.", crud.MinAge, crud.MaxAge)
	case "edit_gender":
		text = "Как указать тебя в анкете?"
		rows = append([][]Button{{CallbackButton("Парень", "edit_gender:male"), CallbackButton("Девушка", "edit_gender:female")}}, rows...)
	case stepEditUniversity:
		text = "Напиши название или сокращение вуза / колледжа. Остальные настройки анкеты сохранятся."
	case "edit_bio":
		text = "Напиши новое описание до 1000 символов. Например: чем увлекаешься, как проводишь выходные или как предложишь провести первую встречу. Отправь «-», чтобы оставить анкету без описания."
	default:
		return b.editProfile(s, "home")
	}
	return b.send(s.ExternalID, withIntro(intro, text), rows)
}
func (b *Bot) editMessage(s *models.BotSession, text string) error {
	if s.Step == "edit_interests" {
		return b.askInterests(s, "Выбери интересы кнопками.")
	}
	if s.Step == "edit_goal" {
		return b.askGoal(s)
	}
	if s.Step == stepEditUniversity {
		return b.offerUniversities(s, text)
	}
	if s.Step == "edit_gender" {
		return b.editPrompt(s, "")
	}
	user, err := b.appUser(s)
	if err != nil {
		return err
	}
	input := crud.UpdateUserInput{}
	switch s.Step {
	case "edit_name":
		if text == "" || len([]rune(text)) > 100 {
			return b.editPrompt(s, "Имя должно содержать от 1 до 100 символов.")
		}
		input.Name = &text
	case "edit_age":
		age, err := strconv.Atoi(text)
		if err != nil || age < crud.MinAge || age > crud.MaxAge {
			return b.editPrompt(s, "Напиши допустимый возраст числом.")
		}
		input.Age = &age
	case "edit_bio":
		if len([]rune(text)) > 1000 {
			return b.editPrompt(s, "Описание слишком длинное.")
		}
		if text == "-" {
			text = ""
		}
		input.Bio = &text
	default:
		return b.editProfile(s, "home")
	}
	updated, err := crud.UpdateUser(b.DB, user.ID, input)
	if errors.Is(err, crud.ErrInvalidInput) {
		return b.editPrompt(s, "Не удалось сохранить значение. Проверь ввод.")
	}
	if err != nil {
		return err
	}
	s.Step = stepMenu
	if err := b.saveSession(s); err != nil {
		return err
	}
	b.confirm("Изменения сохранены")
	return b.sendOwn(s, updated, "Изменения сохранены ✨")
}
func (b *Bot) editChoice(s *models.BotSession, kind, arg string) error {
	expected := stepEditUniversity
	if kind == "edit_gender" {
		expected = "edit_gender"
	}
	if s.Step != expected {
		return b.resume(s, staleButtonText)
	}
	user, err := b.appUser(s)
	if err != nil {
		return err
	}
	input := crud.UpdateUserInput{}
	if kind == "edit_gender" {
		if arg != "male" && arg != "female" {
			return b.editPrompt(s, "")
		}
		input.Gender = &arg
	} else {
		id, ok := userIDArg(arg)
		if !ok {
			return b.editPrompt(s, "Выбери вуз из списка.")
		}
		input.MyUniversityID = &id
	}
	updated, err := crud.UpdateUser(b.DB, user.ID, input)
	if errors.Is(err, crud.ErrInvalidInput) {
		return b.editPrompt(s, "Выбери действующее значение из списка.")
	}
	if err != nil {
		return err
	}
	s.Step = stepMenu
	if err := b.saveSession(s); err != nil {
		return err
	}
	b.confirm("Изменения сохранены")
	return b.sendOwn(s, updated, "Изменения сохранены ✨")
}
func (b *Bot) previewProfile(s *models.BotSession) error {
	if s.DraftPhoto == "" {
		s.Step = stepPhoto
		_ = b.saveSession(s)
		return b.askPhoto(s, "Перед публикацией нужно фото.")
	}
	var token [16]byte
	if _, err := rand.Read(token[:]); err != nil {
		return err
	}
	enteringPreview := s.Step != stepPreview
	s.PreviewToken = hex.EncodeToString(token[:])
	s.Step = stepPreview
	if err := b.saveSession(s); err != nil {
		return err
	}
	draft := models.User{Name: s.DraftName, Age: s.DraftAge, Gender: s.DraftGender, Bio: s.DraftBio, Interests: s.DraftInterests, Goal: s.DraftGoal, Photos: draftPhotos(s)}
	if b.channel() == "telegram" {
		draft.TelegramPhotoID = s.DraftPhoto
	} else {
		draft.MaxPhotoToken = s.DraftPhoto
	}
	if s.DraftUniversityID != nil {
		var university models.University
		if err := b.DB.First(&university, *s.DraftUniversityID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				s.Step = stepUniversity
				s.PreviewToken = ""
				if saveErr := b.saveSession(s); saveErr != nil {
					return saveErr
				}
				return b.askUniversity(s.ExternalID, "Учебное заведение больше недоступно. Выбери другое.")
			}
			return err
		}
		draft.MyUniversity = &university
	}
	// A fresh preview anchors a taller photo card below all uploads. Gallery
	// navigation and callbacks within the preview continue to edit it in place.
	if enteringPreview {
		previous := b.screenReanchor
		b.screenReanchor = true
		defer func() { b.screenReanchor = previous }()
	}
	intro := "Предпросмотр анкеты · ещё не опубликована"
	if b.channel() == channelMax {
		intro += "\nКонтакт после взаимности: " + s.DraftContact
	}
	return b.sendProfileScreen(s.ExternalID, &draft, intro, wizardButtons(stepPreview, [][]Button{{CallbackButton("Опубликовать анкету", "publish:"+s.PreviewToken)}}))
}
func (b *Bot) publishProfile(s *models.BotSession, token string) error {
	var saved models.BotSession
	err := crud.UserCountTransaction(b.DB, func(tx *gorm.DB) error {
		if token == "" {
			return crud.ErrNotFound
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND step = ? AND preview_token = ?", s.ID, stepPreview, token).First(&saved).Error; err != nil {
			return crud.ErrNotFound
		}
		if saved.DraftPhoto == "" {
			return crud.ErrInvalidInput
		}
		if b.channel() == channelMax {
			if _, valid := models.NormalizeMaxContact(saved.DraftContact); !valid {
				return crud.ErrContactRequired
			}
		}
		current := *b
		current.DB = tx
		for i := range saved.DraftPhotos {
			saved.DraftPhotos[i].Order = 0
		}
		user, err := current.saveProfile(&saved, &saved.DraftPhoto)
		if err != nil {
			return err
		}
		if err := crud.RecordReferral(tx, user, saved.ReferredByID); err != nil {
			return err
		}
		if err := current.recordFunnel(tx, &saved, "published"); err != nil {
			return err
		}
		saved.UserID = &user.ID
		saved.Step = stepMenu
		saved.DraftPhoto = ""
		saved.DraftPhotos = []models.ProfilePhoto{}
		saved.PhotoIndex = 0
		saved.PreviewToken = ""
		return current.saveSession(&saved)
	})
	if errors.Is(err, crud.ErrNotFound) {
		return b.resume(s, staleButtonText)
	}
	if errors.Is(err, crud.ErrInvalidInput) {
		return b.send(s.ExternalID, "Не удалось опубликовать анкету. Проверь данные через кнопку «Назад».", wizardButtons(stepPreview, nil))
	}
	if err != nil {
		return err
	}
	*s = saved
	b.confirm("Анкета опубликована")
	return b.send(s.ExternalID, "Анкета опубликована! 🎓\nКонтакт придёт сообщением после взаимной симпатии.", menuKeyboard())
}
func registrationStep(step string) bool {
	switch step {
	case stepName, stepAge, stepGender, stepWho, stepUniversity, stepSearchMode, stepPreferred, stepBio, stepRegistrationContact, stepInterests, stepGoal, stepPhoto, stepPreview:
		return true
	}
	return false
}
func editingStep(step string) bool { return strings.HasPrefix(step, "edit_") && step != stepEditPhoto }
