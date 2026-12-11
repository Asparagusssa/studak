package maxbot

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"

	"studak/internal/crud"
	"studak/internal/models"
)

const verificationButtonLabel = "🛡 Верификация"

func verificationEntry(user *models.User) Button {
	if user != nil && user.IsStudentVerified() {
		return CallbackButton("Только проверенные", "verify:feed")
	}
	return CallbackButton(verificationButtonLabel, "verify:home")
}

// Every main-menu render reloads approval rather than trusting an older button.
func (b *Bot) personalizeVerificationMenu(id int64, rows [][]Button) ([][]Button, error) {
	for i, row := range rows {
		if i == 0 || len(row) != 1 || row[0].Payload != "verify:home" {
			continue
		}
		previousRow := rows[i-1]
		if len(previousRow) != 2 || previousRow[0].Payload != "menu:incoming" || previousRow[1].Payload != "menu:profile" {
			continue
		}
		user, err := b.lookupUser(id)
		if err != nil && !errors.Is(err, crud.ErrNotFound) {
			return nil, err
		}
		result := append([][]Button(nil), rows...)
		result[i] = []Button{verificationEntry(user)}
		return result, nil
	}
	return rows, nil
}

func isVerificationStep(step string) bool {
	return step == stepVerificationPhoto || step == stepVerificationPreview
}

func clearVerificationDraft(s *models.BotSession) {
	s.VerificationPhotoToken = ""
	s.VerificationUniversityID = nil
	s.VerificationToken = ""
}

func (b *Bot) verificationUser(s *models.BotSession) (*models.User, error) {
	return b.appUser(s)
}

func (b *Bot) verificationHome(s *models.BotSession, intro string) error {
	user, err := b.verificationUser(s)
	if errors.Is(err, crud.ErrNotFound) {
		return b.send(s.ExternalID, "Верификация доступна после создания анкеты. Сначала закончим её заполнение.", [][]Button{{CallbackButton("Продолжить анкету", "menu:home")}})
	}
	if err != nil {
		return err
	}
	clearVerificationDraft(s)
	s.Step = stepMenu
	if err := b.saveSession(s); err != nil {
		return err
	}
	if user.IsStudentVerified() {
		return b.verificationPool(s, user, intro)
	}
	text := "Верификация\n\nПосле проверки учёбы можно включить ленту только проверенных анкет. Общая лента доступна и без проверки."
	rows := [][]Button{{CallbackButton("Отправить подтверждение", "verify:begin")}}
	request, err := crud.FindCurrentStudentVerification(b.DB, user.ID)
	if err != nil && !errors.Is(err, crud.ErrNotFound) {
		return err
	}
	if request != nil && user.MyUniversityID != nil && request.UniversityID == *user.MyUniversityID {
		switch request.Status {
		case "pending":
			text += "\n\nСтатус: на рассмотрении. Администратор проверит снимок и сообщит решение."
			rows = [][]Button{{CallbackButton("Отменить заявку", "verify:cancel:"+strconv.FormatUint(uint64(request.ID), 10))}}
		case "rejected":
			text += "\n\nСтатус: подтверждение не принято."
			if request.Reason != "" {
				text += "\nПричина: " + request.Reason
			}
			text += "\nМожно отправить другой снимок."
		case "cancelled":
			text += "\n\nСтатус: заявка отменена. Можно подать новую."
		default:
			text += "\n\nСтатус: для текущего учебного заведения проверка не пройдена."
		}
	} else {
		text += "\n\nСтатус: учёба пока не подтверждена."
	}
	if user.MyUniversityID == nil {
		text += "\nСначала укажи учебное заведение в анкете."
		rows = [][]Button{{CallbackButton("Изменить анкету", "menu:reset")}}
	} else if request == nil || request.Status != models.VerificationPending {
		text += "\n\nПодготовь одно фото студенческого или скриншот личного кабинета. Оставь видимыми учебное заведение и актуальный статус, а личные данные закрой."
	}
	return b.send(s.ExternalID, withIntro(intro, text), append(rows, []Button{CallbackButton("В меню", "menu:home")}))
}

func (b *Bot) verificationPool(s *models.BotSession, user *models.User, intro string) error {
	text := "Учёба подтверждена ✅\n\nВыбери ленту. Остальные настройки поиска сохранятся."
	if user.SearchPool == models.SearchPoolVerified {
		text += "\nСейчас: только проверенные анкеты."
	} else {
		text += "\nСейчас: все подходящие анкеты."
	}
	return b.send(s.ExternalID, withIntro(intro, text), [][]Button{
		{CallbackButton("Только проверенные", "verify:only")},
		{CallbackButton("Все анкеты", "verify:all")},
		{CallbackButton("Смотреть анкеты", "menu:feed"), CallbackButton("В меню", "menu:home")},
	})
}

func (b *Bot) handleVerification(s *models.BotSession, payload string) error {
	action, arg, _ := strings.Cut(payload, ":")
	if action == "home" || action == "feed" {
		return b.verificationHome(s, "")
	}
	user, err := b.verificationUser(s)
	if errors.Is(err, crud.ErrNotFound) {
		return b.verificationHome(s, "")
	}
	if err != nil {
		return err
	}
	switch action {
	case "begin":
		if user.IsStudentVerified() {
			return b.verificationHome(s, "")
		}
		request, err := crud.FindCurrentStudentVerification(b.DB, user.ID)
		if err != nil && !errors.Is(err, crud.ErrNotFound) {
			return err
		}
		if request != nil && request.Status == "pending" {
			return b.verificationHome(s, "Заявка уже на рассмотрении.")
		}
		if user.MyUniversityID == nil {
			return b.verificationHome(s, "")
		}
		clearVerificationDraft(s)
		id := *user.MyUniversityID
		s.VerificationUniversityID = &id
		s.Step = stepVerificationPhoto
		if err := b.saveSession(s); err != nil {
			return err
		}
		return b.askVerificationPhoto(s, "")
	case "submit":
		if s.Step != stepVerificationPreview || arg == "" || arg != s.VerificationToken || s.VerificationPhotoToken == "" || s.VerificationUniversityID == nil {
			return b.verificationHome(s, "Эта кнопка устарела. Проверь актуальный статус заявки.")
		}
		if user.MyUniversityID == nil || *s.VerificationUniversityID != *user.MyUniversityID {
			return b.verificationHome(s, "Учебное заведение изменилось. Нужен новый снимок для текущей анкеты.")
		}
		_, err := crud.SubmitStudentVerification(b.DB, user.ID, b.channel(), s.VerificationPhotoToken, *s.VerificationUniversityID)
		if errors.Is(err, crud.ErrAlreadyExists) {
			return b.verificationHome(s, "Заявка уже на рассмотрении.")
		}
		if errors.Is(err, crud.ErrInvalidInput) || errors.Is(err, crud.ErrNotFound) {
			return b.verificationHome(s, "Данные анкеты изменились. Начни отправку подтверждения заново.")
		}
		if err != nil {
			return err
		}
		return b.verificationHome(s, "Подтверждение отправлено на проверку. Результат придёт в этот бот.")
	case "cancel":
		requestID, ok := userIDArg(arg)
		if !ok {
			return b.verificationHome(s, "Эта кнопка устарела.")
		}
		_, err := crud.CancelStudentVerification(b.DB, user.ID, requestID)
		if errors.Is(err, crud.ErrNotFound) || errors.Is(err, crud.ErrAlreadyExists) {
			return b.verificationHome(s, "Заявка уже рассмотрена или отменена.")
		}
		if err != nil {
			return err
		}
		return b.verificationHome(s, "Заявка отменена. Общая лента по-прежнему доступна.")
	case "only", "all":
		pool := models.SearchPoolAll
		if action == "only" {
			pool = models.SearchPoolVerified
		}
		user, err := crud.SetSearchPool(b.DB, user.ID, pool)
		if errors.Is(err, crud.ErrVerificationRequired) {
			return b.verificationHome(s, "Сначала нужно пройти проверку учёбы. Пока доступна общая лента.")
		}
		if err != nil {
			return err
		}
		clearVerificationDraft(s)
		s.Step = stepMenu
		if err := b.saveSession(s); err != nil {
			return err
		}
		if !user.IsStudentVerified() {
			return b.verificationHome(s, "Включена общая лента.")
		}
		return b.verificationPool(s, user, "Настройки ленты сохранены.")
	default:
		return b.verificationHome(s, staleButtonText)
	}
}

func (b *Bot) askVerificationPhoto(s *models.BotSession, intro string) error {
	return b.send(s.ExternalID, withIntro(intro, "Пришли одно фото или скриншот личного кабинета либо студенческого. На снимке должны быть видны учебное заведение и актуальные сведения об обучении.\n\nПеред отправкой закрой ФИО, лицо, номер документа, QR-код и другие личные данные. Пароль от личного кабинета не нужен. Администратор смотрит только сведения об учёбе.\n\nСнимок получит только команда проверки. Он не появится в анкете. Сначала покажу предпросмотр."), [][]Button{{CallbackButton("Отмена", "verify:home")}})
}

func (b *Bot) receiveVerificationPhoto(s *models.BotSession, body Body) error {
	token, count := body.imageToken()
	if count != 1 || len(body.Attachments) != 1 || token == "" || len(token) > 4096 {
		if s.Step == stepVerificationPreview {
			return b.previewVerification(s, "Выбери действие под снимком или пришли одно новое изображение.")
		}
		return b.askVerificationPhoto(s, "Нужно одно изображение через галерею. Альбомы и файлы не подойдут.")
	}
	user, err := b.verificationUser(s)
	if err != nil {
		return err
	}
	if user.MyUniversityID == nil || s.VerificationUniversityID == nil || *user.MyUniversityID != *s.VerificationUniversityID {
		return b.verificationHome(s, "Учебное заведение изменилось. Начни отправку подтверждения заново.")
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	s.VerificationPhotoToken = token
	s.VerificationToken = hex.EncodeToString(nonce[:])
	s.Step = stepVerificationPreview
	if err := b.saveSession(s); err != nil {
		return err
	}
	return b.previewVerification(s, "")
}

func (b *Bot) previewVerification(s *models.BotSession, intro string) error {
	if s.VerificationPhotoToken == "" || s.VerificationToken == "" {
		return b.askVerificationPhoto(s, "Пришли снимок ещё раз.")
	}
	text := withIntro(intro, "Проверь снимок: учреждение и сведения об учёбе читаются, личные данные закрыты?\n\nПока он не отправлен на проверку. Можно заменить фото или отменить отправку.")
	rows := [][]Button{
		{CallbackButton("Отправить на проверку", "verify:submit:"+s.VerificationToken)},
		{CallbackButton("Заменить фото", "verify:begin"), CallbackButton("Отмена", "verify:home")},
	}
	err := b.transport().SendPhotoContext(b.context(), s.ExternalID, text, rows, map[string]string{"token": s.VerificationPhotoToken})
	var failure PhotoError
	if errors.As(err, &failure) && failure.PhotoUnavailable() {
		clearVerificationDraft(s)
		return b.verificationHome(s, "Не получилось открыть снимок. Начни отправку заново и выбери другое изображение.")
	}
	return err
}
