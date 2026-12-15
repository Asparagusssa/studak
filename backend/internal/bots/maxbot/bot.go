package maxbot

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"studak/internal/crud"
	"studak/internal/logx"
	"studak/internal/models"
)

const (
	channelMax        = "max"
	maxWebhookUpdates = 10

	stepStart               = "start"
	stepName                = "name"
	stepAge                 = "age"
	stepGender              = "gender"
	stepWho                 = "who"
	stepWhoFilter           = "who_filter"
	stepUniversity          = "university"
	stepSearchMode          = "search_mode"
	stepPreferred           = "preferred"
	stepFilterMode          = "filter_mode"
	stepFilterPref          = "filter_preferred"
	stepBio                 = "bio"
	stepPhoto               = "photo"
	stepEditPhoto           = "edit_photo"
	stepContact             = "contact"
	stepRegistrationContact = "registration_contact"
	stepMenu                = "menu"
	stepWrite               = "write"
	stepVerificationPhoto   = "verification_photo"
	stepVerificationPreview = "verification_preview"
)

var errInvalidUpdate = errors.New("invalid MAX update")

type Bot struct {
	DB               *gorm.DB
	Username         string
	callbackMessage  *Message
	callbackID       string
	callbackAnswered bool
	screenReanchor   bool
	Channel          string
	Messenger        Messenger
	Client           *Client
	Secret           string
	ctx              context.Context
}

func New(db *gorm.DB, token, secret string) *Bot {
	return &Bot{
		DB:     db,
		Client: NewClient(token),
		Secret: strings.TrimSpace(secret),
	}
}

func (b *Bot) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	provided := r.Header.Get("X-Max-Bot-Api-Secret")
	if b.Secret == "" || len(provided) != len(b.Secret) || subtle.ConstantTimeCompare([]byte(provided), []byte(b.Secret)) != 1 {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		log.Printf("max webhook: read body: %v", err)
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}
	requestBot := *b
	requestBot.ctx = r.Context()
	requestBot.DB = b.DB.WithContext(r.Context())
	if err := requestBot.HandleBody(raw); err != nil {
		if errors.Is(err, errInvalidUpdate) {
			log.Printf("max webhook: invalid update: %v", err)
			http.Error(w, "invalid update", http.StatusBadRequest)
			return
		}
		logx.Error("MAX webhook processing failed", err)
		http.Error(w, "update failed", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func (b *Bot) HandleBody(raw []byte) error {
	updates := ParseUpdates(raw)
	if len(updates) == 0 {
		return fmt.Errorf("%w: empty or malformed body", errInvalidUpdate)
	}
	if len(updates) > maxWebhookUpdates {
		return fmt.Errorf("%w: batch contains %d updates, maximum is %d", errInvalidUpdate, len(updates), maxWebhookUpdates)
	}
	var first error
	for _, u := range updates {
		if err := b.HandleUpdate(u); err != nil && first == nil {
			first = err
		}
	}
	return first
}

func (b *Bot) HandleUpdate(u Update) error {
	if u.UpdateType == "message_callback" && u.Callback != nil {
		if u.Callback.User.IsBot || (u.Message != nil && u.Message.Recipient.ChatType != "" && u.Message.Recipient.ChatType != "dialog") {
			return nil
		}
	}
	if u.UpdateType == "bot_started" && u.User != nil && u.User.IsBot {
		return nil
	}
	request := *b
	return request.handleOnce(u)
}

func (b *Bot) handleUpdate(u Update) error {
	b.callbackMessage = nil
	b.callbackID = ""
	b.callbackAnswered = false
	b.screenReanchor = false
	if err := b.rememberSuggestedName(u); err != nil {
		return err
	}
	if err := b.rememberTelegramUsername(u); err != nil {
		return err
	}
	switch u.UpdateType {
	case "bot_started":
		if u.User == nil {
			return fmt.Errorf("%w: bot_started without user", errInvalidUpdate)
		}
		maxID, err := u.User.MaxID()
		if err != nil {
			return fmt.Errorf("%w: %v", errInvalidUpdate, err)
		}
		if err := b.captureReferral(maxID, u.Payload); err != nil {
			return err
		}
		return b.onStart(maxID, u.User.DisplayName())
	case "message_created":
		if u.Message == nil {
			return fmt.Errorf("%w: message_created without message", errInvalidUpdate)
		}
		if u.Message.Sender.IsBot {
			return nil
		}
		if u.Message.Recipient.ChatType != "" && u.Message.Recipient.ChatType != "dialog" {
			return nil
		}
		maxID, err := u.Message.Sender.MaxID()
		if err != nil {
			return fmt.Errorf("%w: %v", errInvalidUpdate, err)
		}
		command := strings.ToLower(strings.TrimSpace(u.Message.Body.Text))
		b.screenReanchor = command == "/menu" || command == "/start" || command == "/admin" || command == "меню" || command == "☰ меню" || command == "/menu@"+b.Username
		return b.onMessage(maxID, u.Message.Body)
	case "message_callback":
		if u.Callback == nil {
			return fmt.Errorf("%w: message_callback without callback", errInvalidUpdate)
		}
		maxID, err := u.Callback.User.MaxID()
		if err != nil {
			return fmt.Errorf("%w: %v", errInvalidUpdate, err)
		}
		b.callbackID = u.Callback.CallbackID
		defer b.confirm("")
		b.callbackMessage = u.Message
		err = b.onCallback(maxID, u.Callback.Payload)
		if err != nil {
			b.confirm("Не удалось выполнить действие. Попробуй ещё раз.")
		}
		return err
	default:
		return nil
	}
}

const menuText = "Что хочешь сделать? ✨"
const staleButtonText = "Это кнопка из прошлого шага. Вот где мы остановились:"

func (b *Bot) onStart(maxID int64, displayName string) error {
	if blocked, err := b.accessBlocked(maxID); blocked || err != nil {
		return err
	}
	s, err := b.session(maxID)
	if err != nil {
		return err
	}
	if user, err := b.lookupUser(maxID); err == nil {
		clearVerificationDraft(s)
		id := user.ID
		if err := crud.ReviveNotifications(b.DB, id); err != nil {
			return err
		}
		s.UserID = &id
		s.Step = stepMenu
		s.PeerUserID = nil
		if err := b.saveSession(s); err != nil {
			return err
		}
		if b.channel() == channelMax {
			if _, valid := models.NormalizeMaxContact(user.MaxContact); !valid {
				return b.handleContact(s, "edit")
			}
		}
		if user.Paused {
			return b.pausedMenu(maxID)
		}
		rows := menuKeyboard()
		if s.FeedPeerID != nil {
			payload := "menu:feed"
			if s.FeedInbox {
				payload = "menu:incoming"
			}
			position := 0
			if s.FeedInbox {
				position = 1
			}
			rows[position] = []Button{CallbackButton("▶️ Продолжить просмотр", payload)}
		}
		if s.UndoToken != "" && s.UndoReactionID != nil {
			rows = append(rows, []Button{CallbackButton("↩️ Вернуть предыдущую", "undo:"+s.UndoToken)})
		}
		return b.send(maxID, fmt.Sprintf("С возвращением, %s! ✨\nХочешь посмотреть, кто есть в ленте?", user.Name), rows)
	} else if !errors.Is(err, crud.ErrNotFound) {
		return err
	}
	if s.Step != stepStart && s.Step != "" && s.Step != stepMenu {
		return b.resume(s, "Продолжим с того места, где остановились.")
	}
	s.Step = stepName
	if err := b.saveSession(s); err != nil {
		return err
	}
	text := "Привет! Это Студак 🎓\nЗдесь можно знакомиться со студентами своего вуза или колледжа и искать в других учебных заведениях. Заполни анкету с фото, и я покажу, кто есть в ленте. После взаимного лайка вы получите контакты друг друга для общения напрямую.\n\n" + b.onboardingPrompt(1, "Как тебя зовут?")
	if displayName != "" {
		text += fmt.Sprintf("\nМожешь написать «%s» или выбрать другое имя.", displayName)
	}
	return b.send(maxID, text, nameButtons(s))
}

func (b *Bot) onMessage(maxID int64, body Body) (result error) {
	text := strings.TrimSpace(body.Text)
	s, err := b.session(maxID)
	if err != nil {
		return err
	}
	if parts := strings.Fields(text); len(parts) == 2 && parts[0] == "/start" {
		body.StartPayload = parts[1]
		text = "/start"
	}
	if text == "/start" && body.StartPayload != "" {
		if err := b.captureReferral(maxID, body.StartPayload); err != nil {
			return err
		}
	}
	lower := strings.ToLower(text)
	if lower == "/id" {
		return b.send(maxID, fmt.Sprintf("Твой ID в %s: %d", b.channel(), maxID), nil)
	}
	if blocked, err := b.accessBlocked(maxID); blocked || err != nil {
		return err
	}
	if lower == "/admin" {
		return b.adminHome(maxID, "")
	}
	if strings.HasPrefix(lower, "/staff ") {
		return b.staffCommand(s, text)
	}
	if lower == "/cancel" && isVerificationStep(s.Step) {
		return b.verificationHome(s, "Отправку подтверждения отменили.")
	}
	if lower == "/cancel" && s.Step == stepWrite {
		return b.cancelWrite(s)
	}
	if lower == "/start" || lower == "/menu" || lower == "меню" || lower == "☰ меню" || lower == "старт" || lower == "начать" {
		if err := b.clearAdminPending(s); err != nil {
			return err
		}
		name := ""
		if user, err := b.lookupUser(maxID); err == nil {
			name = user.Name
		}
		return b.onStart(maxID, name)
	}
	if handled, err := b.staffInput(s, text); handled || err != nil {
		return err
	}
	if registrationStep(s.Step) || s.Step == stepStart || s.Step == stepEditPhoto {
		// Text and uploads arrive below the previous prompt. Move only navigation,
		// then clean up the processed input where the messenger permits it.
		previous := b.screenReanchor
		b.screenReanchor = true
		defer func() {
			b.screenReanchor = previous
			if result == nil {
				b.cleanFormInput(maxID, body)
			}
		}()
	}
	if lower == "назад" && registrationStep(s.Step) {
		return b.wizardBack(s, s.Step)
	}
	if editingStep(s.Step) {
		if len(body.Attachments) > 0 {
			return b.editPrompt(s, "Здесь нужен текст или выбор кнопкой.")
		}
		return b.editMessage(s, text)
	}
	if s.Step == stepPreview {
		return b.previewProfile(s)
	}
	if s.Step == stepWrite {
		if s.PeerUserID != nil {
			return b.showMatch(s, strconv.FormatUint(uint64(*s.PeerUserID), 10))
		}
		return b.cancelWrite(s)
	}
	if s.Step == "report_text" {
		return b.reportText(s, body)
	}
	if s.Step == stepContact || s.Step == stepRegistrationContact {
		return b.saveMaxContact(s, body)
	}
	if strings.HasPrefix(s.Step, deleteStepPrefix) {
		return b.sendDeleteConfirmation(s)
	}
	if s.Step == stepBlock {
		return b.resume(s, "")
	}
	if isVerificationStep(s.Step) {
		return b.receiveVerificationPhoto(s, body)
	}
	_, images := body.imageToken()
	if s.Step == stepPhoto || s.Step == stepEditPhoto {
		return b.receivePhotos(s, body)
	}
	if images > 0 {
		if s.Step == stepMenu {
			return b.send(maxID, "Чтобы поставить фото на анкету, открой «Моя анкета» → «Фото» и отправь его там.", menuKeyboard())
		}
		return b.resume(s, "К фото вернёмся в конце анкеты. Продолжим:")
	}
	if s.Step == stepMenu || s.Step == "" {
		switch lower {
		case "анкеты", "смотреть", "лента":
			return b.showNext(s)
		case "профиль", "анкета":
			return b.showOwn(s)
		case "фильтр", "поиск":
			return b.beginFilter(s)
		case "кого искать":
			return b.beginWhoFilter(s)
		case "кто меня лайкнул":
			return b.showIncoming(s)
		case "мэтчи", "мои мэтчи":
			return b.showMatches(s, 0)
		}
	}

	switch s.Step {
	case stepName, stepStart, "":
		return b.acceptName(s, text)
	case stepAge:
		age, err := strconv.Atoi(text)
		if err != nil || age < crud.MinAge || age > crud.MaxAge {
			return b.send(maxID, fmt.Sprintf("Напиши возраст числом, например 20. Здесь можно указать от %d до %d лет.", crud.MinAge, crud.MaxAge), wizardButtons(stepAge, nil))
		}
		s.DraftAge = age
		s.Step = stepGender
		if err := b.saveSession(s); err != nil {
			return err
		}
		return b.askGender(maxID)
	case stepGender:
		return b.askGender(maxID)
	case stepWho, stepWhoFilter:
		return b.askWho(s)
	case stepUniversity, stepPreferred, stepFilterPref:
		return b.offerUniversities(s, text)
	case stepSearchMode, stepFilterMode:
		return b.askSearchMode(maxID, s.Step == stepFilterMode)
	case stepInterests:
		return b.askInterests(s, "Выбери кнопками или нажми «Не указывать».")
	case stepGoal:
		return b.askGoal(s)
	case stepBio:
		if text == "" || len([]rune(text)) > 1000 {
			return b.send(maxID, "Расскажи, чем увлекаешься и как любишь проводить время. Можно написать, как предложишь провести первую встречу. Напиши пару слов о себе (до 1000 символов) или нажми «Без описания».", bioKeyboard())
		}
		if text != "-" && !strings.EqualFold(text, "пропустить") {
			s.DraftBio = text
		} else {
			s.DraftBio = ""
		}
		return b.beginRegistrationContact(s, "")
	case stepMenu:
		return b.send(maxID, menuText, menuKeyboard())
	default:
		s.Step = stepMenu
		_ = b.saveSession(s)
		return b.send(maxID, menuText, menuKeyboard())
	}
}

func (b *Bot) onCallback(maxID int64, payload string) error {
	s, err := b.session(maxID)
	if err != nil {
		return err
	}
	if blocked, err := b.accessBlocked(maxID); blocked || err != nil {
		return err
	}
	kind, arg, _ := strings.Cut(payload, ":")
	if kind == "admin" {
		return b.onAdmin(s, arg)
	}
	if s.AdminAction != "" {
		if err := b.clearAdminPending(s); err != nil {
			return err
		}
	}
	if kind == "verify" {
		return b.handleVerification(s, arg)
	}
	switch kind {
	case "edit":
		return b.editProfile(s, arg)
	case "edit_uni", "edit_gender":
		return b.editChoice(s, kind, arg)
	case "publish":
		return b.publishProfile(s, arg)
	case "wizard":
		action, expected, _ := strings.Cut(arg, ":")
		if action == "back" {
			return b.wizardBack(s, expected)
		}
		if action == "keep_photo" && s.Step == stepPhoto && s.DraftPhoto != "" {
			photo := s.DraftPhoto
			return b.finishOnboarding(s, &photo)
		}
		return b.resume(s, staleButtonText)
	case "gender":
		if s.Step != stepGender {
			return b.resume(s, staleButtonText)
		}
		if arg != "male" && arg != "female" {
			return b.askGender(maxID)
		}
		s.DraftGender = arg
		s.Step = stepWho
		if err := b.saveSession(s); err != nil {
			return err
		}
		return b.askWho(s)
	case "who":
		if s.Step != stepWho && s.Step != stepWhoFilter {
			return b.resume(s, staleButtonText)
		}
		if !models.IsValidSearchGender(arg) {
			return b.askWho(s)
		}
		if s.Step == stepWhoFilter {
			return b.saveWhoFilter(s, arg)
		}
		s.DraftSearchGender = arg
		s.Step = stepUniversity
		if err := b.saveSession(s); err != nil {
			return err
		}
		return b.askUniversity(maxID, "")
	case "uni":
		if s.Step != stepUniversity {
			return b.resume(s, staleButtonText)
		}
		id, err := strconv.ParseUint(arg, 10, 64)
		if err != nil {
			return b.send(maxID, "Не получилось выбрать вуз. Напиши его название, чтобы обновить список.", nil)
		}
		uid := uint(id)
		s.DraftUniversityID = &uid
		s.Step = stepSearchMode
		if err := b.saveSession(s); err != nil {
			return err
		}
		return b.askSearchMode(maxID, false)
	case "mode":
		if s.Step != stepSearchMode && s.Step != stepFilterMode {
			return b.resume(s, staleButtonText)
		}
		if !models.IsValidSearchMode(arg) {
			return b.askSearchMode(maxID, s.Step == stepFilterMode)
		}
		filterOnly := s.Step == stepFilterMode
		previousMode := s.DraftSearchMode
		s.DraftSearchMode = arg
		if arg == models.SearchModeSelected {
			if filterOnly {
				s.Step = stepFilterPref
			} else {
				s.Step = stepPreferred
			}
			if previousMode != models.SearchModeSelected {
				s.DraftPreferred = ""
			}
			if err := b.saveSession(s); err != nil {
				return err
			}
			return b.askPreferred(s, "")
		}
		if filterOnly {
			return b.saveFilter(s)
		}
		return b.beginInterests(s)
	case "pref":
		if s.Step != stepPreferred && s.Step != stepFilterPref {
			return b.resume(s, staleButtonText)
		}
		id, err := strconv.ParseUint(arg, 10, 64)
		if err != nil || id == 0 {
			return b.askPreferred(s, "Не получилось добавить вуз. Найди его ещё раз по названию.")
		}
		previous := s.DraftPreferred
		var added bool
		s.DraftPreferred, added = appendID(s.DraftPreferred, uint(id))
		if !added {
			return b.send(maxID, fmt.Sprintf("В списке уже %d вузов. Нажми «Готово», чтобы сохранить выбор.", crud.MaxPreferredUniversities), preferredKeyboard())
		}
		if previous == s.DraftPreferred {
			return b.askPreferred(s, "Этот вуз уже в списке.")
		}
		if err := b.saveSession(s); err != nil {
			return err
		}
		return b.askPreferred(s, fmt.Sprintf("Вуз добавлен · всего %d.", len(parseIDs(s.DraftPreferred))))
	case "pref_done":
		if s.Step != stepPreferred && s.Step != stepFilterPref {
			return b.resume(s, staleButtonText)
		}
		if len(parseIDs(s.DraftPreferred)) == 0 {
			return b.askPreferred(s, "Список пока пуст.")
		}
		if s.Step == stepFilterPref {
			return b.saveFilter(s)
		}
		return b.beginInterests(s)
	case "pref_back":
		if s.Step == stepPreferred {
			s.Step = stepSearchMode
		} else if s.Step == stepFilterPref {
			s.Step = stepFilterMode
		} else {
			return b.resume(s, staleButtonText)
		}
		if err := b.saveSession(s); err != nil {
			return err
		}
		return b.askSearchMode(maxID, s.Step == stepFilterMode)
	case "bio_skip":
		if s.Step != stepBio {
			return b.resume(s, staleButtonText)
		}
		s.DraftBio = ""
		return b.beginRegistrationContact(s, "")
	case "photo":
		switch arg {
		case "skip":
			if s.Step == stepPhoto {
				return b.askPhoto(s, "Фото обязательно: без него анкету нельзя опубликовать.")
			}
		case "edit":
			if _, err := b.appUser(s); err != nil {
				if errors.Is(err, crud.ErrNotFound) {
					return b.resume(s, staleButtonText)
				}
				return err
			}
			return b.beginPhoto(s, stepEditPhoto)
		case "remove":
			if s.Step == stepEditPhoto {
				return b.askPhoto(s, "Фото обязательно: его можно заменить, но нельзя удалить.")
			}
		}
		return b.resume(s, staleButtonText)
	case "privacy":
		return b.handlePrivacy(s, arg)
	case "contact":
		return b.handleContact(s, arg)
	case "block", "more":
		return b.askBlock(s, arg)
	case "undo":
		return b.undoSkip(s, arg)
	case "report", "report_reason", "report_submit", "report_cancel":
		return b.handleReport(s, kind, arg)
	case "contact_confirm", "contact_retry":
		return b.confirmContact(s, kind, arg)
	case "interest":
		return b.interestChoice(s, arg)
	case "goal":
		return b.goalChoice(s, arg)
	case "name":
		if arg == "use" && s.Step == stepName && s.SuggestedName != "" {
			return b.acceptName(s, s.SuggestedName)
		}
		return b.resume(s, staleButtonText)
	case "gallery":
		return b.gallery(s, arg)
	case "photos":
		return b.photosAction(s, arg)
	case "rated":
		return nil
	case "like", "skip", "like_back", "skip_in":
		return b.react(s, arg, kind == "like" || kind == "like_back", kind == "like_back" || kind == "skip_in")
	case "match":
		return b.showMatch(s, arg)
	case "write":
		return b.beginWrite(s, arg)
	case "cancel_write":
		if s.Step == stepWrite {
			return b.cancelWrite(s)
		}
		return b.resume(s, staleButtonText)
	case "matches":
		offset, err := strconv.Atoi(arg)
		if err != nil || offset < 0 || offset > 10000 {
			return b.showMatches(s, 0)
		}
		return b.showMatches(s, offset)
	case "menu":
		switch arg {
		case "feed":
			return b.showNext(s)
		case "profile":
			return b.showOwn(s)
		case "incoming":
			return b.showIncoming(s)
		case "filter":
			return b.beginFilter(s)
		case "who":
			return b.beginWhoFilter(s)
		case "invite":
			return b.showInvite(s)
		case "reset":
			return b.editProfile(s, "home")
		case "home":
			return b.onStart(maxID, "")
		}
		return b.resume(s, staleButtonText)
	default:
		return b.resume(s, staleButtonText)
	}
}

func (b *Bot) askGender(maxID int64) error {
	return b.send(maxID, b.onboardingPrompt(3, "Как указать тебя в анкете?"), wizardButtons(stepGender, [][]Button{
		{CallbackButton("Парень", "gender:male"), CallbackButton("Девушка", "gender:female")},
	}))
}

func (b *Bot) askSearchMode(maxID int64, filterOnly bool) error {
	text := b.onboardingPrompt(6, "Где хочешь знакомиться? Этот выбор можно поменять позже.")
	if filterOnly {
		text = "Где искать новые анкеты? 🎓"
	}
	rows := [][]Button{
		{CallbackButton("В моём учебном заведении", "mode:"+models.SearchModeMyOnly)},
		{CallbackButton("В выбранных учебных заведениях", "mode:"+models.SearchModeSelected)},
		{CallbackButton("Во всех учебных заведениях", "mode:"+models.SearchModeAll)},
	}
	if !filterOnly {
		rows = wizardButtons(stepSearchMode, rows)
	} else {
		rows = append(rows, []Button{CallbackButton("В меню", "menu:home")})
	}
	return b.send(maxID, text, rows)
}

func (b *Bot) askUniversity(maxID int64, intro string) error {
	return b.send(maxID, withIntro(intro, b.onboardingPrompt(5, "Где ты учишься? Напиши название или сокращение вуза или колледжа, например УдГУ или ИПЭК. Можно написать часть названия — предложу близкие варианты.")), wizardButtons(stepUniversity, nil))
}

func (b *Bot) askBio(maxID int64, intro string) error {
	return b.send(maxID, withIntro(intro, b.onboardingPrompt(9, "Расскажи о себе (до 1000 символов).\n\nМожно ответить на один из вопросов:\n• Чем увлекаешься после пар?\n• Как любишь проводить выходные?\n• Как предложишь провести первую встречу?\n\nОписание можно пропустить.")), bioKeyboard())
}

func (b *Bot) askPreferred(s *models.BotSession, intro string) error {
	return b.send(s.ExternalID, withIntro(intro, "Напиши название вуза или колледжа и выбери его из списка. Так можно добавить несколько учебных заведений. Когда закончишь, нажми «Готово»."), preferredKeyboard())
}

func preferredKeyboard() [][]Button {
	return [][]Button{{CallbackButton("Готово · продолжить", "pref_done:")}, {CallbackButton("Назад к фильтрам", "pref_back:")}}
}

func bioKeyboard() [][]Button {
	return wizardButtons(stepBio, [][]Button{{CallbackButton("Без описания", "bio_skip:")}})
}

func withIntro(intro, text string) string {
	if intro == "" {
		return text
	}
	return intro + "\n\n" + text
}

func (b *Bot) resume(s *models.BotSession, intro string) error {
	if s.Step == "report_reason" {
		return b.reportReasons(s)
	}
	if s.Step == "report_confirm" {
		return b.reportConfirmation(s)
	}
	if s.Step == "report_text" {
		return b.send(s.ExternalID, "Опиши причину жалобы текстом (до 1000 символов).", [][]Button{{CallbackButton("Отмена", "report_cancel:"+s.ReportToken)}})
	}
	if s.Step == stepInterests || s.Step == "edit_interests" {
		return b.askInterests(s, intro)
	}
	if s.Step == stepGoal || s.Step == "edit_goal" {
		return b.askGoal(s)
	}
	if editingStep(s.Step) {
		return b.editPrompt(s, intro)
	}
	if s.Step == stepPreview {
		return b.previewProfile(s)
	}
	id := s.ExternalID
	if strings.HasPrefix(s.Step, deleteStepPrefix) {
		return b.sendDeleteConfirmation(s)
	}
	switch s.Step {
	case stepBlock:
		if s.PeerUserID != nil {
			return b.askBlock(s, strconv.FormatUint(uint64(*s.PeerUserID), 10))
		}
		return b.send(id, menuText, menuKeyboard())
	case stepAge:
		return b.send(id, withIntro(intro, b.onboardingPrompt(2, "Сколько тебе лет? Напиши число, например 20.")), wizardButtons(stepAge, nil))
	case stepGender:
		return b.askGender(id)
	case stepWho, stepWhoFilter:
		return b.askWho(s)
	case stepUniversity:
		return b.askUniversity(id, intro)
	case stepSearchMode, stepFilterMode:
		return b.askSearchMode(id, s.Step == stepFilterMode)
	case stepPreferred, stepFilterPref:
		return b.askPreferred(s, intro)
	case stepBio:
		return b.askBio(id, intro)
	case stepPhoto, stepEditPhoto:
		return b.askPhoto(s, intro)
	case stepWrite:
		return b.cancelWrite(s)
	case stepContact, stepRegistrationContact:
		return b.askMaxContact(s, intro)
	case stepVerificationPhoto:
		return b.askVerificationPhoto(s, intro)
	case stepVerificationPreview:
		return b.previewVerification(s, intro)
	case stepMenu:
		return b.send(id, menuText, menuKeyboard())
	default:
		return b.send(id, withIntro(intro, b.onboardingPrompt(1, "Как тебя зовут? Напиши имя для анкеты.")), nameButtons(s))
	}
}

func (b *Bot) offerUniversities(s *models.BotSession, query string) error {
	preferred := s.Step == stepPreferred || s.Step == stepFilterPref
	if s.Step == stepEditUniversity && (query == "" || len([]rune(query)) > crud.MaxUniversitySearchRunes) {
		return b.editPrompt(s, "Напиши название вуза или колледжа.")
	}
	if query == "" || len([]rune(query)) > crud.MaxUniversitySearchRunes {
		if preferred {
			return b.askPreferred(s, "Напиши название или сокращение вуза или колледжа, например УдГУ или ИПЭК.")
		}
		return b.askUniversity(s.ExternalID, "Напиши название или сокращение вуза или колледжа, например УдГУ или ИПЭК.")
	}
	unis, err := crud.SearchUniversities(b.DB, query)
	if err != nil {
		return err
	}
	if len(unis) == 0 {
		text := "Не нашёл такое учебное заведение. Попробуй сокращение или часть названия, например «УдГУ» или «политехнический»."
		if preferred {
			return b.send(s.ExternalID, text, preferredKeyboard())
		}
		rows := wizardButtons(stepUniversity, nil)
		if s.Step == stepEditUniversity {
			rows = [][]Button{{CallbackButton("← Назад", "edit:home")}}
		}
		return b.send(s.ExternalID, text, rows)
	}
	ids := make([]uint, 0, len(unis))
	for _, u := range unis {
		ids = append(ids, u.ID)
	}
	counts, err := crud.UniversityRegistrations(b.DB, b.channel(), ids)
	if err != nil {
		return err
	}
	prefix := "uni"
	if s.Step == stepEditUniversity {
		prefix = "edit_uni"
	}
	if preferred {
		prefix = "pref"
	}
	rows := make([][]Button, 0, len(unis)+1)
	for _, u := range unis {
		label := u.ShortName
		if label == "" {
			label = u.Name
		}
		if len([]rune(label)) > 32 {
			label = string([]rune(label)[:31]) + "…"
		}
		rows = append(rows, []Button{CallbackButton(fmt.Sprintf("%s · %d чел.", label, counts[u.ID]), fmt.Sprintf("%s:%d", prefix, u.ID))})
	}
	if preferred {
		rows = append(rows, preferredKeyboard()...)
	} else if s.Step == stepEditUniversity {
		rows = append(rows, []Button{CallbackButton("← Назад", "edit:home")})
	} else {
		rows = wizardButtons(stepUniversity, rows)
	}
	return b.send(s.ExternalID, "Выбери учебное заведение из подходящих и похожих вариантов.\nРядом — число зарегистрированных в этом мессенджере, включая анкеты на паузе. Заблокированные не учитываются. Размер ленты зависит также от возраста, пола и фильтров:", rows)
}

func (b *Bot) finishOnboarding(s *models.BotSession, photoToken *string) error {
	if b.channel() == channelMax {
		if _, valid := models.NormalizeMaxContact(s.DraftContact); !valid {
			return b.beginRegistrationContact(s, "Перед публикацией нужен контакт для связи.")
		}
	}
	if photoToken == nil || strings.TrimSpace(*photoToken) == "" {
		return b.askPhoto(s, "Фото обязательно: без него анкету нельзя опубликовать.")
	}
	s.DraftPhoto = *photoToken
	if len(s.DraftPhotos) == 0 {
		s.DraftPhotos = []models.ProfilePhoto{{Token: *photoToken}}
	}
	return b.previewProfile(s)
}

func (b *Bot) saveProfile(s *models.BotSession, photoToken *string) (*models.User, error) {
	if b.channel() == channelMax {
		contact, valid := models.NormalizeMaxContact(s.DraftContact)
		if !valid {
			return nil, crud.ErrContactRequired
		}
		s.DraftContact = contact
	}
	mode := s.DraftSearchMode
	if mode == "" {
		mode = models.SearchModeAll
	}
	maxID := s.ExternalID
	prefs := parseIDs(s.DraftPreferred)
	if s.UserID != nil {
		in := crud.UpdateUserInput{
			Name:      &s.DraftName,
			Age:       &s.DraftAge,
			Gender:    &s.DraftGender,
			Bio:       &s.DraftBio,
			Interests: &s.DraftInterests, Goal: &s.DraftGoal, Photos: &s.DraftPhotos,
			MaxPhotoToken:          b.photoUpdate(photoToken).MaxPhotoToken,
			TelegramPhotoID:        b.photoUpdate(photoToken).TelegramPhotoID,
			MyUniversityID:         s.DraftUniversityID,
			SearchMode:             &mode,
			PreferredUniversityIDs: &prefs,
		}
		if s.DraftSearchGender != "" {
			in.SearchGender = &s.DraftSearchGender
		}
		if b.channel() == "telegram" {
			in.TelegramUsername = &s.MessengerUsername
		} else {
			in.MaxContact = &s.DraftContact
		}
		return crud.UpdateUser(b.DB, *s.UserID, in)
	}
	in := crud.CreateUserInput{
		MaxID:     &maxID,
		Name:      s.DraftName,
		Age:       s.DraftAge,
		Gender:    s.DraftGender,
		Bio:       s.DraftBio,
		Interests: s.DraftInterests, Goal: s.DraftGoal, Photos: s.DraftPhotos,
		MyUniversityID:         s.DraftUniversityID,
		SearchMode:             mode,
		SearchGender:           s.DraftSearchGender,
		PreferredUniversityIDs: prefs,
	}
	if b.channel() == "telegram" {
		in.TelegramID = &maxID
		in.MaxID = nil
		in.TelegramUsername = s.MessengerUsername
	} else {
		in.MaxContact = s.DraftContact
	}
	if photoToken != nil {
		if b.channel() == "telegram" {
			in.TelegramPhotoID = *photoToken
		} else {
			in.MaxPhotoToken = *photoToken
		}
	}
	user, err := crud.CreateUser(b.DB, in)
	if err == nil {
		return user, nil
	}
	if !errors.Is(err, crud.ErrAlreadyExists) {
		return nil, err
	}
	existing, err := b.lookupUser(maxID)
	if err != nil {
		return nil, err
	}
	s.UserID = &existing.ID
	return b.saveProfile(s, photoToken)
}

func (b *Bot) beginFilter(s *models.BotSession) error {
	if _, err := b.appUser(s); err != nil {
		s.Step = stepName
		_ = b.saveSession(s)
		return b.send(s.ExternalID, "Чтобы начать знакомства, нужно заполнить анкету.\n\n"+b.onboardingPrompt(1, "Как тебя зовут?"), nil)
	}
	s.Step = stepFilterMode
	if err := b.saveSession(s); err != nil {
		return err
	}
	return b.askSearchMode(s.ExternalID, true)
}

func (b *Bot) saveFilter(s *models.BotSession) error {
	user, err := b.appUser(s)
	if err != nil {
		return err
	}
	mode := s.DraftSearchMode
	prefs := parseIDs(s.DraftPreferred)
	in := crud.UpdateUserInput{SearchMode: &mode}
	if mode == models.SearchModeSelected {
		in.PreferredUniversityIDs = &prefs
	}
	if _, err := crud.UpdateUser(b.DB, user.ID, in); err != nil {
		return err
	}
	s.Step = stepMenu
	if err := b.saveSession(s); err != nil {
		return err
	}
	text := "Теперь в ленте будут анкеты из всех учебных заведений."
	switch mode {
	case models.SearchModeMyOnly:
		text = "Теперь в ленте будут анкеты только из твоего учебного заведения."
	case models.SearchModeSelected:
		text = "Теперь в ленте будут анкеты из выбранных учебных заведений."
	}
	b.confirm("Настройки сохранены")
	return b.send(s.ExternalID, text, menuKeyboard())
}

func clearDraft(s *models.BotSession) {
	s.DraftPhoto = ""
	s.DraftPhotos = []models.ProfilePhoto{}
	s.DraftInterests = []string{}
	s.DraftGoal = ""
	s.PreviewToken = ""
	s.DraftName = ""
	s.DraftAge = 0
	s.DraftGender = ""
	s.DraftSearchGender = ""
	s.DraftBio = ""
	s.DraftContact = ""
	s.PendingContact, s.ContactToken = "", ""
	s.DraftUniversityID = nil
	s.DraftSearchMode = ""
	s.DraftPreferred = ""
}

func (b *Bot) showOwn(s *models.BotSession) error {
	user, err := b.appUser(s)
	if err != nil {
		s.Step = stepName
		_ = b.saveSession(s)
		return b.send(s.ExternalID, "Чтобы начать знакомства, нужно заполнить анкету.\n\n"+b.onboardingPrompt(1, "Как тебя зовут?"), nil)
	}
	s.Step = stepMenu
	_ = b.saveSession(s)
	return b.sendOwn(s, user, "Твоя анкета ✨")
}

func (b *Bot) showNext(s *models.BotSession) error {
	if blocked, err := b.datingBlocked(s.ExternalID); blocked || err != nil {
		return err
	}
	user, err := b.appUser(s)
	if err != nil {
		s.Step = stepName
		_ = b.saveSession(s)
		return b.send(s.ExternalID, "Чтобы начать знакомства, нужно заполнить анкету.\n\n"+b.onboardingPrompt(1, "Как тебя зовут?"), nil)
	}
	if err := b.leaveWrite(s); err != nil {
		return err
	}
	next, err := b.pendingCandidate(s, user.ID, false)
	if errors.Is(err, crud.ErrNotLaunched) {
		_, err = b.datingBlocked(s.ExternalID)
		return err
	}
	if errors.Is(err, crud.ErrContactRequired) {
		return b.handleContact(s, "edit")
	}
	if errors.Is(err, crud.ErrProfilePaused) {
		return b.pausedMenu(s.ExternalID)
	}
	if errors.Is(err, crud.ErrNoProfiles) {
		s.Step = stepMenu
		_ = b.saveSession(s)
		return b.emptyFeed(s, user.ID)
	}
	if err != nil {
		return err
	}
	s.Step = stepMenu
	_ = b.saveSession(s)
	return b.sendAssessment(s, next, false)
}

func (b *Bot) appUser(s *models.BotSession) (*models.User, error) {
	if s.UserID != nil {
		user, err := crud.GetUser(b.DB, *s.UserID)
		if err == nil && user.Platform() != b.channel() {
			return nil, crud.ErrNotFound
		}
		return user, err
	}
	user, err := b.lookupUser(s.ExternalID)
	if err != nil {
		return nil, err
	}
	id := user.ID
	s.UserID = &id
	_ = b.saveSession(s)
	return user, nil
}

func (b *Bot) session(maxID int64) (*models.BotSession, error) {
	if maxID <= 0 {
		return nil, fmt.Errorf("invalid MAX user_id")
	}
	var s models.BotSession
	err := b.DB.Where("channel = ? AND external_id = ?", b.channel(), maxID).First(&s).Error
	if err == nil {
		return &s, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	seed := models.BotSession{Channel: b.channel(), ExternalID: maxID, Step: stepStart}
	if err := b.DB.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "channel"}, {Name: "external_id"}},
		DoNothing: true,
	}).Create(&seed).Error; err != nil {
		return nil, err
	}
	err = b.DB.Where("channel = ? AND external_id = ?", b.channel(), maxID).First(&s).Error
	if err != nil {
		return nil, err
	}
	return &s, nil
}

// A stale webhook can update a session, but it must not recreate a session
// that was removed when its owner deleted the profile.
func (b *Bot) saveSession(s *models.BotSession) error {
	if !isVerificationStep(s.Step) {
		clearVerificationDraft(s)
	}
	return b.DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(s).Select("*").Omit("id", "created_at", "funnel_mask", "feed_peer_id", "feed_inbox", "feed_message", "undo_reaction_id", "undo_token", "undo_inbox", "undo_message").Updates(s).Error; err != nil {
			return err
		}
		return b.sessionFunnel(tx, s)
	})
}

func (b *Bot) send(userID int64, text string, keyboard [][]Button) error {
	var err error
	keyboard, err = b.personalizeVerificationMenu(userID, keyboard)
	if err != nil {
		return err
	}
	mainMenu := false
	hasFeed := false
	hasProfile := false
	for _, row := range keyboard {
		for _, button := range row {
			if button.Payload == "menu:profile" {
				hasProfile = true
			}
			if button.Payload == "menu:feed" {
				hasFeed = true
			}
		}
	}
	mainMenu = hasFeed && hasProfile
	if mainMenu || strings.HasPrefix(text, "Привет! Это Студак") {
		stats, err := crud.VisibleRegisteredUsers(b.DB)
		if err != nil {
			return err
		}
		count := stats.Max
		platform := "MAX"
		if b.channel() == "telegram" {
			count = stats.Telegram
			platform = "Telegram"
		}
		text += fmt.Sprintf("\n\nУже зарегистрировано: %d · в %s: %d", stats.Total, platform, count)
	}
	if mainMenu {
		started, err := crud.DatingStarted(b.DB)
		if err != nil {
			return err
		}
		if !started && !strings.Contains(text, "готовится к запуску") {
			text += "\nСейчас собираем анкеты. Знакомства откроются после запуска."
		}
		if b.hasStaffAccess(userID) {
			keyboard = append(keyboard, []Button{CallbackButton("Админка", "admin:home")})
		}
	}
	if err := b.sendScreen(userID, text, keyboard, nil); err != nil {
		logx.Error(fmt.Sprintf("MAX send to user %d failed", userID), err)
		return err
	}
	return nil
}

func (b *Bot) context() context.Context {
	if b != nil && b.ctx != nil {
		return b.ctx
	}
	return context.Background()
}

func menuKeyboard() [][]Button {
	return [][]Button{
		{CallbackButton("✨ Смотреть анкеты", "menu:feed")},
		{CallbackButton("💌 Лайки", "menu:incoming"), CallbackButton("Моя анкета", "menu:profile")},
		{CallbackButton(verificationButtonLabel, "verify:home")},
		{CallbackButton("Где искать", "menu:filter"), CallbackButton("Кого искать", "menu:who")},
		{CallbackButton("Пригласить друзей", "menu:invite")},
		{CallbackButton("⚙️ Настройки", "privacy:home")},
	}
}

func formatProfile(u *models.User) string {
	uni := "учебное заведение не указано"
	if u.MyUniversity != nil {
		if u.MyUniversity.ShortName != "" {
			uni = u.MyUniversity.ShortName
		} else {
			uni = u.MyUniversity.Name
		}
	}
	gender := ""
	switch u.Gender {
	case "male":
		gender = "парень"
	case "female":
		gender = "девушка"
	case "other":
		gender = "другое"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s, %d", u.Name, u.Age)
	if gender != "" {
		fmt.Fprintf(&b, " · %s", gender)
	}
	fmt.Fprintf(&b, "\n🎓 %s", uni)
	if u.IsStudentVerified() {
		b.WriteString("\n✅ Учёба подтверждена")
	}
	if u.Goal != "" {
		fmt.Fprintf(&b, "\nИщет: %s", crud.GoalLabels[u.Goal])
	}
	names := []string{}
	for _, tag := range u.Interests {
		if label := crud.InterestLabels[tag]; label != "" {
			names = append(names, label)
		}
	}
	if len(names) > 0 {
		fmt.Fprintf(&b, "\nИнтересы: %s", strings.Join(names, ", "))
	}
	if strings.TrimSpace(u.Bio) != "" {
		fmt.Fprintf(&b, "\n\n%s", u.Bio)
	}
	return b.String()
}

func parseIDs(s string) []uint {
	if strings.TrimSpace(s) == "" {
		return []uint{}
	}
	parts := strings.Split(s, ",")
	out := make([]uint, 0, len(parts))
	seen := map[uint]struct{}{}
	for _, p := range parts {
		n, err := strconv.ParseUint(strings.TrimSpace(p), 10, 64)
		if err != nil || n == 0 {
			continue
		}
		id := uint(n)
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func appendID(s string, id uint) (string, bool) {
	ids := parseIDs(s)
	for _, existing := range ids {
		if existing == id {
			return s, true
		}
	}
	if len(ids) >= crud.MaxPreferredUniversities {
		return s, false
	}
	ids = append(ids, id)
	parts := make([]string, 0, len(ids))
	seen := map[uint]struct{}{}
	for _, x := range ids {
		if _, ok := seen[x]; ok {
			continue
		}
		seen[x] = struct{}{}
		parts = append(parts, strconv.FormatUint(uint64(x), 10))
	}
	return strings.Join(parts, ","), true
}
