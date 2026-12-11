package maxbot

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"gorm.io/gorm"
	"studak/internal/crud"
	"studak/internal/models"
)

var verificationRejectionReasons = map[string]string{
	"blur": "Фото нечитаемое. Пришлите чёткое изображение документа.",
	"data": "На фото не видно названия учебного заведения. Перед повторной отправкой закрой личные данные.",
	"date": "Документ не подтверждает обучение в настоящее время.",
	"uni":  "Учебное заведение в документе не совпадает с выбранным в анкете.",
}

func (b *Bot) verificationStaff(id int64) error {
	role, err := crud.StaffRole(b.DB, b.channel(), id)
	if err != nil {
		return err
	}
	if !crud.StaffCan(role, crud.StaffModerate) {
		return crud.ErrStaffForbidden
	}
	return nil
}

func (b *Bot) onVerificationAdmin(s *models.BotSession, action, arg string) error {
	if err := b.verificationStaff(s.ExternalID); err != nil {
		return err
	}
	switch action {
	case "vhome":
		if err := b.clearAdminPending(s); err != nil {
			return err
		}
		return b.adminVerificationHome(s.ExternalID, "")
	case "vqueue":
		if err := b.clearAdminPending(s); err != nil {
			return err
		}
		offset, _ := strconv.Atoi(arg)
		if offset < 0 || offset > 1000000 {
			offset = 0
		}
		return b.adminVerificationQueue(s, offset)
	case "vapprove", "vreject", "vreason":
		idText, reasonCode, _ := strings.Cut(arg, ":")
		requestID, ok := userIDArg(idText)
		if !ok {
			return b.adminVerificationHome(s.ExternalID, "Заявка недоступна.")
		}
		request, user, err := b.pendingVerificationForStaff(requestID)
		if errors.Is(err, crud.ErrNotFound) || errors.Is(err, crud.ErrAlreadyExists) {
			return b.adminVerificationHome(s.ExternalID, "Заявка уже обработана или отменена. Обнови очередь.")
		}
		if err != nil {
			return err
		}
		if s.AdminAction != "vproof" || s.AdminTarget != request.ID {
			return b.adminVerificationHome(s.ExternalID, "Сначала открой подтверждение этой заявки в очереди.")
		}
		if action == "vreject" {
			rows := [][]Button{}
			for _, reason := range []struct{ code, label string }{{"blur", "Фото нечитаемое"}, {"data", "Не видно названия вуза"}, {"date", "Нет актуального подтверждения учёбы"}, {"uni", "Другое учебное заведение"}} {
				rows = append(rows, []Button{CallbackButton(reason.label, fmt.Sprintf("admin:vreason:%d:%s", request.ID, reason.code))})
			}
			rows = append(rows, []Button{CallbackButton("Назад к очереди", "admin:vqueue:0")})
			return b.send(s.ExternalID, fmt.Sprintf("Заявка #%d. Выбери причину отказа. Её получит участник; до подтверждения решение не применяется.", request.ID), rows)
		}
		if action == "vapprove" {
			if !usableVerificationProof(request.ProofToken) {
				return b.adminVerificationHome(s.ExternalID, "Подтверждение недоступно. Одобрить заявку не получилось.")
			}
			return b.prepareAdminAction(s, "vapprove", request.ID, fmt.Sprintf("Подтвердить учёбу участника %s по заявке #%d? Статус будет действовать только для учебного заведения из этой заявки.", user.Name, request.ID))
		}
		reason, ok := verificationRejectionReasons[reasonCode]
		if !ok {
			return b.adminVerificationHome(s.ExternalID, "Выбери причину отказа заново.")
		}
		return b.prepareAdminAction(s, "vrej_"+reasonCode, request.ID, fmt.Sprintf("Отклонить заявку #%d?\nПричина для участника: %s\nПосле отказа можно отправить новое подтверждение.", request.ID, reason))
	default:
		return b.adminVerificationHome(s.ExternalID, "")
	}
}

func (b *Bot) adminVerificationHome(id int64, intro string) error {
	if err := b.verificationStaff(id); err != nil {
		return err
	}
	tg, err := crud.CountPendingStudentVerifications(b.DB, "telegram")
	if err != nil {
		return err
	}
	mx, err := crud.CountPendingStudentVerifications(b.DB, "max")
	if err != nil {
		return err
	}
	var statuses []struct {
		Status string
		Count  int64
	}
	if err := b.DB.Model(&models.StudentVerificationRequest{}).Select("status, COUNT(*) AS count").Where("channel = ?", b.channel()).Group("status").Scan(&statuses).Error; err != nil {
		return err
	}
	counts := map[string]int64{}
	for _, row := range statuses {
		counts[row.Status] = row.Count
	}
	local := tg
	if b.channel() == "max" {
		local = mx
	}
	text := fmt.Sprintf("Проверка учёбы\nОжидают: Telegram — %d, MAX — %d; всего — %d.\n\nТекущий мессенджер: %s\nОжидают: %d\nОдобрено заявок: %d\nОтклонено: %d\nОтменено: %d\n\nОчередь идёт от самых ранних заявок. Подтверждения доступны только модераторам того же мессенджера.", tg, mx, tg+mx, b.channel(), local, counts[models.VerificationApproved], counts[models.VerificationRejected], counts[models.VerificationCancelled])
	return b.send(id, withIntro(intro, text), [][]Button{{CallbackButton(fmt.Sprintf("Очередь · %d", local), "admin:vqueue:0")}, {CallbackButton("Обновить", "admin:vhome"), CallbackButton("В админку", "admin:home")}})
}

func (b *Bot) pendingVerificationForStaff(id uint) (*models.StudentVerificationRequest, *models.User, error) {
	request, err := crud.GetStudentVerificationRequest(b.DB, id)
	if err != nil {
		return nil, nil, err
	}
	if request.Channel != b.channel() {
		return nil, nil, crud.ErrNotFound
	}
	if request.Status != models.VerificationPending {
		return nil, nil, crud.ErrAlreadyExists
	}
	user, err := crud.GetUser(b.DB, request.UserID)
	if err != nil {
		return nil, nil, err
	}
	if user.Platform() != b.channel() || user.Banned || user.MyUniversityID == nil || *user.MyUniversityID != request.UniversityID {
		return nil, nil, crud.ErrNotFound
	}
	return request, user, nil
}

func usableVerificationProof(token string) bool {
	return token != "" && len(token) <= 4096 && !strings.Contains(token, "://") && !strings.ContainsAny(token, "\r\n\x00")
}

func (b *Bot) adminVerificationQueue(s *models.BotSession, offset int) error {
	id := s.ExternalID
	if err := b.verificationStaff(id); err != nil {
		return err
	}
	requests, err := crud.ListPendingStudentVerifications(b.DB, b.channel(), offset, 2)
	if err != nil {
		return err
	}
	if len(requests) == 0 {
		if offset > 0 {
			return b.adminVerificationQueue(s, 0)
		}
		return b.adminVerificationHome(id, "В этом мессенджере нет заявок на проверку.")
	}
	request, user, err := b.pendingVerificationForStaff(requests[0].ID)
	if errors.Is(err, crud.ErrNotFound) || errors.Is(err, crud.ErrAlreadyExists) {
		return b.adminVerificationHome(id, "Очередь изменилась. Открой её заново.")
	}
	if err != nil {
		return err
	}
	uni := fmt.Sprintf("#%d", request.UniversityID)
	if user.MyUniversity != nil {
		uni = user.MyUniversity.Name
	}
	text := fmt.Sprintf("Проверка учёбы · заявка #%d\n%s\nУчебное заведение: %s\nПолучена: %s UTC\n\nПодтверждение предназначено только для проверки учёбы. Не пересылай и не сохраняй документ.", request.ID, user.Name, uni, request.CreatedAt.UTC().Format("02.01.2006 15:04"))
	var navigation [][]Button
	var nav []Button
	if offset > 0 {
		nav = append(nav, CallbackButton("← Назад", fmt.Sprintf("admin:vqueue:%d", offset-1)))
	}
	if len(requests) > 1 {
		nav = append(nav, CallbackButton("Следующая →", fmt.Sprintf("admin:vqueue:%d", offset+1)))
	}
	if len(nav) > 0 {
		navigation = append(navigation, nav)
	}
	navigation = append(navigation, []Button{CallbackButton("К проверке учёбы", "admin:vhome")})
	if !usableVerificationProof(request.ProofToken) {
		return b.send(id, text+"\n\nПодтверждение недоступно. Одобрение без просмотра документа не предусмотрено.", navigation)
	}
	disposition := []Button{CallbackButton("Подтвердить учёбу", fmt.Sprintf("admin:vapprove:%d", request.ID)), CallbackButton("Отклонить", fmt.Sprintf("admin:vreject:%d", request.ID))}
	rows := append([][]Button{disposition}, navigation...)
	if err := b.transport().SendPhotoContext(b.context(), id, text, rows, map[string]string{"token": request.ProofToken}); err != nil {
		var photoErr PhotoError
		if errors.As(err, &photoErr) && photoErr.PhotoUnavailable() {
			retry := []Button{CallbackButton("Открыть ещё раз", fmt.Sprintf("admin:vqueue:%d", offset))}
			return b.send(id, "Подтверждение по этой заявке не удалось открыть. Можно перейти к другим заявкам и вернуться позже.", append([][]Button{retry}, navigation...))
		}
		return err
	}
	return b.DB.Model(s).Updates(map[string]any{"admin_action": "vproof", "admin_target": request.ID}).Error
}

func (b *Bot) applyVerificationReview(tx *gorm.DB, actor int64, action string, target uint) (*models.StudentVerificationRequest, error) {
	approved := action == "vapprove"
	reason := ""
	if approved {
		request, err := crud.GetStudentVerificationRequest(tx, target)
		if err != nil {
			return nil, err
		}
		if !usableVerificationProof(request.ProofToken) {
			return nil, crud.ErrInvalidInput
		}
	} else {
		var ok bool
		reason, ok = verificationRejectionReasons[strings.TrimPrefix(action, "vrej_")]
		if !ok {
			return nil, crud.ErrInvalidInput
		}
	}
	return crud.ReviewStudentVerification(tx, target, crud.StudentVerificationReview{ReviewerChannel: b.channel(), ReviewerExternalID: actor, Approved: approved, Reason: reason, Authorize: func(locked *gorm.DB) error {
		return crud.RequireStaffCapability(locked, b.channel(), actor, crud.StaffModerate)
	}})
}

func (b *Bot) afterVerificationReview(actor int64, request *models.StudentVerificationRequest) error {
	user, err := crud.GetUser(b.DB, request.UserID)
	if err != nil {
		return err
	}
	_, destination, channel := b.destination(user)
	if channel != b.channel() || destination <= 0 || request.Channel != b.channel() {
		return crud.ErrNotFound
	}
	text := "Учёба подтверждена ✅\nТеперь в анкете есть отметка, а в главном меню доступна лента «Только проверенные»."
	button := verificationEntry(user)
	if request.Status == models.VerificationRejected {
		text = "Проверка учёбы не пройдена.\nПричина: " + request.Reason + "\nМожно отправить новый снимок через «Верификацию»."
	}
	if err := b.send(destination, text, [][]Button{{button}}); err != nil {
		// Keep an explicit one-time retry in the reviewer's session. The review
		// itself is already committed and must never be applied a second time.
		s, loadErr := b.session(actor)
		if loadErr != nil {
			return loadErr
		}
		return b.prepareAdminAction(s, "vnotify", request.ID, "Решение сохранено, но уведомление участнику не доставлено. Подтверди повторную отправку уведомления; решение повторно применяться не будет.")
	}
	return b.adminVerificationHome(actor, "Решение сохранено. Участник уведомлён.")
}
