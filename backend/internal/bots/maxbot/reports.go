package maxbot

import (
	"errors"
	"fmt"
	"gorm.io/gorm"
	"strconv"
	"strings"
	"studak/internal/crud"
	"studak/internal/models"
	"unicode/utf8"
)

func reportButton(id uint) Button {
	return CallbackButton("Пожаловаться", fmt.Sprintf("report:%d", id))
}
func reportReasonName(reason string) string {
	switch reason {
	case "spam":
		return "Спам"
	case "photo":
		return "Чужое фото"
	case "abuse":
		return "Оскорбления"
	default:
		return "Другое"
	}
}
func (b *Bot) reportReasons(s *models.BotSession) error {
	rows := [][]Button{}
	for _, reason := range []string{"spam", "photo", "abuse", "other"} {
		rows = append(rows, []Button{CallbackButton(reportReasonName(reason), "report_reason:"+s.ReportToken+":"+reason)})
	}
	rows = append(rows, []Button{CallbackButton("Отмена", "report_cancel:"+s.ReportToken)})
	return b.send(s.ExternalID, "Что случилось? Жалобу увидит администратор. Собеседнику мы не сообщим, кто её отправил.", rows)
}
func (b *Bot) handleReport(s *models.BotSession, kind, arg string) error {
	me, err := b.appUser(s)
	if errors.Is(err, crud.ErrNotFound) {
		return b.onStart(s.ExternalID, "")
	}
	if err != nil {
		return err
	}
	if kind == "report" {
		peer, ok := userIDArg(arg)
		if !ok || peer == me.ID {
			return b.onStart(s.ExternalID, "")
		}
		target, err := crud.GetUser(b.DB, peer)
		if errors.Is(err, crud.ErrNotFound) || (err == nil && target.Platform() != b.channel()) {
			b.confirm("Анкета недоступна")
			return b.onStart(s.ExternalID, "")
		}
		if err != nil {
			return err
		}
		token, err := newActionToken()
		if err != nil {
			return err
		}
		s.ReportTargetID = &peer
		s.ReportToken = token
		s.ReportReason = ""
		s.ReportDetails = ""
		s.Step = "report_reason"
		if err := b.saveSession(s); err != nil {
			return err
		}
		return b.reportReasons(s)
	}
	token, reason, _ := strings.Cut(arg, ":")
	if token == "" || token != s.ReportToken || s.ReportTargetID == nil || !strings.HasPrefix(s.Step, "report_") {
		b.confirm("Эта кнопка устарела")
		return b.onStart(s.ExternalID, "")
	}
	if kind == "report_cancel" {
		s.ReportToken = ""
		s.ReportTargetID = nil
		s.ReportReason = ""
		s.ReportDetails = ""
		s.Step = stepMenu
		if err := b.saveSession(s); err != nil {
			return err
		}
		return b.onStart(s.ExternalID, "")
	}
	if kind == "report_reason" && s.Step == "report_reason" {
		if !crud.ValidReportReason(reason) {
			return b.reportReasons(s)
		}
		s.ReportReason = reason
		if reason == "other" {
			s.Step = "report_text"
			if err := b.saveSession(s); err != nil {
				return err
			}
			return b.send(s.ExternalID, "Коротко опиши, что произошло (до 1000 символов).", [][]Button{{CallbackButton("Отмена", "report_cancel:"+s.ReportToken)}})
		}
		s.Step = "report_confirm"
		if err := b.saveSession(s); err != nil {
			return err
		}
		return b.reportConfirmation(s)
	}
	if kind == "report_submit" && s.Step == "report_confirm" {
		// Include session consumption in the report/block transaction.
		err := b.DB.Transaction(func(tx *gorm.DB) error {
			if _, err := crud.SubmitReport(tx, me.ID, *s.ReportTargetID, b.channel(), s.ReportReason, s.ReportDetails); err != nil {
				return err
			}
			result := tx.Model(s).Where("report_token = ? AND step = ?", s.ReportToken, "report_confirm").Updates(map[string]any{"step": stepMenu, "report_target_id": nil, "report_token": "", "report_reason": "", "report_details": "", "feed_peer_id": nil, "feed_message": "", "undo_reaction_id": nil, "undo_token": "", "undo_message": ""})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return crud.ErrNotFound
			}
			return nil
		})
		if errors.Is(err, crud.ErrNotFound) {
			b.confirm("Анкета недоступна")
			return b.onStart(s.ExternalID, "")
		}
		if err != nil {
			return err
		}
		b.confirm("Жалоба отправлена, анкета скрыта")
		return b.onStart(s.ExternalID, "")
	}
	return b.resume(s, staleButtonText)
}
func (b *Bot) reportText(s *models.BotSession, body Body) error {
	text := strings.TrimSpace(body.Text)
	if s.ReportTargetID == nil || s.ReportToken == "" {
		return b.onStart(s.ExternalID, "")
	}
	if len(body.Attachments) > 0 || text == "" || utf8.RuneCountInString(text) > 1000 {
		return b.send(s.ExternalID, "Пришли описание текстом: от 1 до 1000 символов.", [][]Button{{CallbackButton("Отмена", "report_cancel:"+s.ReportToken)}})
	}
	s.ReportDetails = text
	s.Step = "report_confirm"
	if err := b.saveSession(s); err != nil {
		return err
	}
	return b.reportConfirmation(s)
}
func (b *Bot) reportConfirmation(s *models.BotSession) error {
	text := "Причина: " + reportReasonName(s.ReportReason)
	if s.ReportDetails != "" {
		text += "\n" + s.ReportDetails
	}
	return b.send(s.ExternalID, text+"\n\nОтправить жалобу и скрыть анкету? Вы перестанете видеть анкеты друг друга. Уже полученные контакты останутся в переписке.", [][]Button{{CallbackButton("Отправить и скрыть", "report_submit:"+s.ReportToken)}, {CallbackButton("Отмена", "report_cancel:"+s.ReportToken)}})
}
func (b *Bot) adminReports(s *models.BotSession, offset int) error {
	const page = 8
	rows, err := crud.AdminReports(b.DB, b.channel(), offset, page+1)
	if err != nil {
		return err
	}
	if len(rows) == 0 && offset > 0 {
		return b.adminReports(s, 0)
	}
	buttons := [][]Button{}
	for _, r := range rows[:min(len(rows), page)] {
		label := fmt.Sprintf("#%d · %s", r.ID, reportReasonName(r.Reason))
		if r.Target != nil {
			label += " · " + r.Target.Name
		}
		buttons = append(buttons, []Button{CallbackButton(label, fmt.Sprintf("admin:report:%d", r.ID))})
	}
	navigation := []Button{}
	if offset > 0 {
		navigation = append(navigation, CallbackButton("← Назад", fmt.Sprintf("admin:reports:%d", max(0, offset-page))))
	}
	if len(rows) > page {
		navigation = append(navigation, CallbackButton("Дальше →", fmt.Sprintf("admin:reports:%d", offset+page)))
	}
	if len(navigation) > 0 {
		buttons = append(buttons, navigation)
	}
	buttons = append(buttons, []Button{CallbackButton("В админку", "admin:home")})
	text := "Открытые жалобы · " + b.channel()
	if len(rows) == 0 {
		text += "\nЖалоб нет."
	}
	return b.send(s.ExternalID, text, buttons)
}
func (b *Bot) adminReport(s *models.BotSession, raw string) error {
	id, ok := userIDArg(raw)
	if !ok {
		return b.adminReports(s, 0)
	}
	r, err := crud.AdminReport(b.DB, b.channel(), id)
	if errors.Is(err, crud.ErrNotFound) {
		return b.adminReports(s, 0)
	}
	if err != nil {
		return err
	}
	author := "удалён"
	if r.ReporterID != nil {
		author = "#" + strconv.FormatUint(uint64(*r.ReporterID), 10)
	}
	text := fmt.Sprintf("Жалоба #%d · %s\nПричина: %s\nОтправитель: %s\nСтатус: %s", r.ID, r.Channel, reportReasonName(r.Reason), author, r.Status)
	if r.Details != "" {
		text += "\n\n" + r.Details
	}
	buttons := [][]Button{}
	if r.Target != nil {
		buttons = append(buttons, []Button{CallbackButton("Заблокировать пользователя", fmt.Sprintf("admin:ban:%d", r.Target.ID))})
	}
	if r.Status == "open" {
		buttons = append(buttons, []Button{CallbackButton("Закрыть жалобу", fmt.Sprintf("admin:report_close:%d", r.ID))})
	}
	buttons = append(buttons, []Button{CallbackButton("К жалобам", "admin:reports:0")})
	if r.Target != nil {
		return b.sendProfileScreen(s.ExternalID, r.Target, text, buttons)
	}
	return b.send(s.ExternalID, text+"\nАнкета удалена.", buttons)
}
