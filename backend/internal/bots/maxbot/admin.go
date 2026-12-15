package maxbot

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"gorm.io/gorm"
	"studak/internal/crud"
	"studak/internal/models"
)

func configuredAdmin(channel string, id int64) bool {
	return crud.ConfiguredOwner(channel, id)
}
func (b *Bot) isAdmin(id int64) bool {
	role, err := crud.StaffRole(b.DB, b.channel(), id)
	return err == nil && crud.StaffCan(role, crud.StaffAdmin)
}
func protectedAdmin(u *models.User) bool {
	return (u.TelegramID != nil && configuredAdmin("telegram", *u.TelegramID)) || (u.MaxID != nil && configuredAdmin("max", *u.MaxID))
}

func (b *Bot) accessBlocked(id int64) (bool, error) {
	user, err := b.lookupUser(id)
	if errors.Is(err, crud.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !user.Banned {
		return false, nil
	}
	return true, b.send(id, "Доступ к Студаку заблокирован администратором.", nil)
}
func (b *Bot) datingBlocked(id int64) (bool, error) {
	started, err := crud.DatingStarted(b.DB)
	if err != nil {
		return true, err
	}
	if started {
		return false, nil
	}
	return true, b.send(id, "Студак готовится к запуску 🎓\nРегистрация уже открыта. Пока собираем анкеты, знакомства недоступны. Свою анкету можно заполнить или изменить уже сейчас.", menuKeyboard())
}

func (b *Bot) adminHome(id int64, intro string) error {
	if !b.hasStaffAccess(id) {
		return b.send(id, "Нет доступа к админке. Твой ID можно узнать командой /id.", nil)
	}
	role, err := crud.StaffRole(b.DB, b.channel(), id)
	if err != nil {
		return err
	}
	pending, err := crud.CountPendingStudentVerifications(b.DB, b.channel())
	if err != nil {
		return err
	}
	if !crud.StaffCan(role, crud.StaffAdmin) {
		return b.send(id, withIntro(intro, "Админка\nРоль: модератор\nПроверка заявок доступна только в текущем мессенджере."), [][]Button{{CallbackButton(fmt.Sprintf("Проверка учёбы · %d", pending), "admin:vhome")}, {CallbackButton("В меню", "menu:home")}})
	}
	stats, err := crud.RegisteredUsers(b.DB)
	if err != nil {
		return err
	}
	started, err := crud.DatingStarted(b.DB)
	if err != nil {
		return err
	}
	status := "Сбор анкет. Знакомства ещё не запущены."
	if started {
		status = "Знакомства запущены в Telegram и MAX."
	}
	text := fmt.Sprintf("Админка\n%s\n\nВсего зарегистрировано: %d\nTelegram: %d\nMAX: %d\nДругие: %d\nЗаблокировано: %d", status, stats.Total, stats.Telegram, stats.Max, stats.Web, stats.Banned)
	reportCount, err := crud.OpenReportCount(b.DB, b.channel())
	if err != nil {
		return err
	}
	rows := [][]Button{{CallbackButton("Все пользователи", "admin:users:0")}, {CallbackButton("Сбросить пропуски у всех", "admin:reset:0")}}
	rows = append(rows, []Button{CallbackButton(fmt.Sprintf("Проверка учёбы · %d", pending), "admin:vhome")})
	if role == crud.StaffOwner {
		rows = append(rows, []Button{CallbackButton("Команда", "admin:staff"), CallbackButton("Журнал ролей", "admin:stafflog:0")})
	}
	rows = append(rows, []Button{CallbackButton("Статистика регистрации", "admin:funnel")})
	rows = append(rows, []Button{CallbackButton(fmt.Sprintf("Жалобы · %d", reportCount), "admin:reports:0")})
	if !started {
		rows = append(rows, []Button{CallbackButton("Запустить знакомства", "admin:launch:0")})
	}
	rows = append(rows, []Button{CallbackButton("Обновить", "admin:home"), CallbackButton("В меню", "menu:home")})
	return b.send(id, withIntro(intro, text), rows)
}

func (b *Bot) adminUsers(id int64, offset int) error {
	const page = 8
	users, err := crud.AdminUsers(b.DB, offset, page+1)
	if err != nil {
		return err
	}
	if len(users) == 0 && offset > 0 {
		return b.adminUsers(id, 0)
	}
	var rows [][]Button
	for _, u := range users[:min(page, len(users))] {
		mark := ""
		if u.Banned {
			mark = "⛔ "
		}
		name := []rune(strings.Join(strings.Fields(u.Name), " "))
		if len(name) > 20 {
			name = append(name[:19], '…')
		}
		rows = append(rows, []Button{CallbackButton(fmt.Sprintf("%s#%d %s · %s", mark, u.ID, string(name), u.Platform()), fmt.Sprintf("admin:user:%d", u.ID))})
	}
	var pages []Button
	if offset > 0 {
		pages = append(pages, CallbackButton("← Назад", fmt.Sprintf("admin:users:%d", max(0, offset-page))))
	}
	if len(users) > page {
		pages = append(pages, CallbackButton("Дальше →", fmt.Sprintf("admin:users:%d", offset+page)))
	}
	if len(pages) > 0 {
		rows = append(rows, pages)
	}
	rows = append(rows, []Button{CallbackButton("В админку", "admin:home")})
	return b.send(id, "Пользователи Telegram и MAX\nВыбери пользователя для управления анкетой.", rows)
}

func (b *Bot) adminUser(id int64, target uint, intro string) error {
	user, err := crud.GetUser(b.DB, target)
	if errors.Is(err, crud.ErrNotFound) {
		return b.adminHome(id, "Пользователь уже удалён.")
	}
	if err != nil {
		return err
	}
	status := "Активен"
	if user.Paused {
		status = "На паузе"
	}
	if user.Banned {
		status = "Заблокирован администратором"
	}
	text := fmt.Sprintf("#%d · %s\n%s\nСтатус: %s", user.ID, user.Platform(), formatProfile(user), status)
	action, label := "ban", "Заблокировать"
	if user.Banned {
		action, label = "unban", "Разблокировать"
	}
	rows := [][]Button{{CallbackButton(label, fmt.Sprintf("admin:%s:%d", action, target))}, {CallbackButton("Сбросить пропуски", fmt.Sprintf("admin:reset:%d", target))}, {CallbackButton("К списку", "admin:users:0"), CallbackButton("В админку", "admin:home")}}
	return b.send(id, withIntro(intro, text), rows)
}

func (b *Bot) onAdmin(s *models.BotSession, raw string) error {
	// Every callback is authorized independently, including confirmations and old buttons.
	if !b.hasStaffAccess(s.ExternalID) {
		return b.send(s.ExternalID, "Нет доступа к админке.", nil)
	}
	action, arg, _ := strings.Cut(raw, ":")
	role, err := crud.StaffRole(b.DB, b.channel(), s.ExternalID)
	if err != nil {
		return err
	}
	if strings.HasPrefix(action, "v") {
		return b.onVerificationAdmin(s, action, arg)
	}
	if strings.HasPrefix(action, "staff") {
		if !crud.StaffCan(role, crud.StaffManage) {
			return b.send(s.ExternalID, "Менять роли и просматривать журнал может только владелец.", nil)
		}
		return b.onStaffAdmin(s, action, arg)
	}
	if action != "home" && action != "confirm" && action != "cancel" && !crud.StaffCan(role, crud.StaffAdmin) {
		return b.send(s.ExternalID, "Это действие доступно администратору или владельцу.", nil)
	}
	switch action {
	case "funnel":
		return b.adminFunnel(s.ExternalID)
	case "reports":
		offset, err := strconv.Atoi(arg)
		if err != nil || offset < 0 || offset > 1000000 {
			offset = 0
		}
		return b.adminReports(s, offset)
	case "report":
		return b.adminReport(s, arg)
	case "report_close":
		id, ok := userIDArg(arg)
		if !ok {
			return b.adminReports(s, 0)
		}
		if err := crud.CloseReport(b.DB, b.channel(), id); err != nil && !errors.Is(err, crud.ErrNotFound) {
			return err
		}
		b.confirm("Жалоба закрыта")
		return b.adminReports(s, 0)
	case "home":
		if err := b.clearAdminPending(s); err != nil {
			return err
		}
		return b.adminHome(s.ExternalID, "")
	case "users":
		if err := b.clearAdminPending(s); err != nil {
			return err
		}
		offset, err := strconv.Atoi(arg)
		if err != nil || offset < 0 || offset > 1000000 {
			offset = 0
		}
		return b.adminUsers(s.ExternalID, offset)
	case "user":
		if err := b.clearAdminPending(s); err != nil {
			return err
		}
		target, ok := userIDArg(arg)
		if !ok {
			return b.adminHome(s.ExternalID, "")
		}
		return b.adminUser(s.ExternalID, target, "")
	case "confirm":
		return b.confirmAdmin(s, arg)
	case "ban", "unban", "reset", "launch":
		n, err := strconv.ParseUint(arg, 10, 32)
		if err != nil {
			return b.adminHome(s.ExternalID, "")
		}
		target := uint(n)
		if (action == "ban" || action == "unban") && target == 0 {
			return b.adminHome(s.ExternalID, "")
		}
		if action == "launch" && target != 0 {
			return b.adminHome(s.ExternalID, "")
		}
		if target != 0 {
			u, err := crud.GetUser(b.DB, target)
			if err != nil {
				return b.adminHome(s.ExternalID, "Пользователь недоступен.")
			}
			if action == "ban" && protectedAdmin(u) {
				return b.adminUser(s.ExternalID, target, "Администратора нельзя заблокировать.")
			}
		}
		var random [16]byte
		if _, err := rand.Read(random[:]); err != nil {
			return err
		}
		token := hex.EncodeToString(random[:])
		if err := b.DB.Model(s).Updates(map[string]any{"admin_token": token, "admin_action": action, "admin_target": target}).Error; err != nil {
			return err
		}
		text := "Запустить знакомства сразу в Telegram и MAX? Зарегистрированные участники получат уведомление в своём мессенджере. Регистрация останется открытой."
		switch action {
		case "ban":
			text = fmt.Sprintf("Заблокировать пользователя #%d? Он не сможет пользоваться ботом, а его анкета исчезнет из выдачи. Анкета сохранится.", target)
		case "unban":
			text = fmt.Sprintf("Снять блокировку пользователя #%d?", target)
		case "reset":
			scope := fmt.Sprintf("у пользователя #%d", target)
			if target == 0 {
				scope = "у всех пользователей"
			}
			text = "Сбросить пропуски " + scope + "? Пропущенные анкеты снова смогут попасть в ленту. Лайки и блокировки сохранятся."
		}
		return b.send(s.ExternalID, text, [][]Button{{CallbackButton("Подтвердить", "admin:confirm:"+token), CallbackButton("Отмена", "admin:cancel")}})
	case "cancel":
		if err := b.DB.Model(s).Updates(map[string]any{"admin_token": "", "admin_action": "", "admin_target": 0}).Error; err != nil {
			return err
		}
		return b.adminHome(s.ExternalID, "Действие отменено.")
	default:
		return b.adminHome(s.ExternalID, "")
	}
}

func (b *Bot) confirmAdmin(s *models.BotSession, token string) error {
	if token == "" {
		return b.adminHome(s.ExternalID, "Подтверждение устарело.")
	}
	var changed int64
	var action string
	var reviewed *models.StudentVerificationRequest
	var roleAudit *models.StaffAudit
	err := crud.UserCountTransaction(b.DB, func(tx *gorm.DB) error {
		// Serialize staff decisions before touching user or session rows.
		if err := crud.RequireStaffCapability(tx, b.channel(), s.ExternalID, crud.StaffModerate); err != nil {
			return err
		}
		var pending models.BotSession
		if err := tx.Where("id = ? AND channel = ? AND external_id = ? AND admin_token = ?", s.ID, b.channel(), s.ExternalID, token).First(&pending).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return crud.ErrNotFound
			}
			return err
		}
		action = pending.AdminAction
		if strings.HasPrefix(action, "role_") {
			var err error
			roleAudit, err = b.applyStaffRole(tx, s.ExternalID, action, pending.AdminTarget)
			if err != nil {
				return err
			}
		} else if action == "vapprove" || strings.HasPrefix(action, "vrej_") {
			var err error
			reviewed, err = b.applyVerificationReview(tx, s.ExternalID, action, pending.AdminTarget)
			if err != nil {
				return err
			}
		} else if action == "vnotify" {
			var err error
			reviewed, err = crud.GetStudentVerificationRequest(tx, pending.AdminTarget)
			if err != nil {
				return err
			}
			if reviewed.Channel != b.channel() || reviewed.ReviewerChannel != b.channel() || reviewed.ReviewerExternalID != s.ExternalID || (reviewed.Status != models.VerificationApproved && reviewed.Status != models.VerificationRejected) {
				return crud.ErrNotFound
			}
		} else {
			if err := crud.RequireStaffCapability(tx, b.channel(), s.ExternalID, crud.StaffAdmin); err != nil {
				return err
			}
			if action == "ban" {
				user, err := crud.GetUser(tx, pending.AdminTarget)
				if err != nil {
					return err
				}
				if protectedAdmin(user) {
					return crud.ErrInvalidInput
				}
			}
			switch action {
			case "ban", "unban":
				if err := crud.SetUserBanned(tx, pending.AdminTarget, action == "ban"); err != nil {
					return err
				}
			case "reset":
				var err error
				changed, err = crud.ResetSkips(tx, pending.AdminTarget)
				if err != nil {
					return err
				}
			case "launch":
				if err := crud.StartDating(tx); err != nil {
					return err
				}
			default:
				return crud.ErrNotFound
			}
		}
		// Verification can lock a user and then that user's session. Consume the
		// confirmation after the action to keep the same lock order. If another
		// request replaced the token in the meantime, roll back the action.
		result := tx.Model(&pending).Where("admin_token = ?", token).Updates(map[string]any{"admin_token": "", "admin_action": "", "admin_target": 0})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return crud.ErrNotFound
		}
		return nil
	})
	if errors.Is(err, crud.ErrStaffForbidden) {
		return b.send(s.ExternalID, "Недостаточно прав. Действие не выполнено.", nil)
	}
	if errors.Is(err, crud.ErrNotFound) || errors.Is(err, crud.ErrInvalidInput) || errors.Is(err, crud.ErrAlreadyExists) || errors.Is(err, crud.ErrBanned) {
		return b.adminHome(s.ExternalID, "Подтверждение устарело или действие недоступно.")
	}
	if err != nil {
		return err
	}
	if reviewed != nil {
		return b.afterVerificationReview(s.ExternalID, reviewed)
	}
	if roleAudit != nil {
		return b.send(s.ExternalID, fmt.Sprintf("Права изменены: %s · %d → %s.\nИзменение записано в журнал.", roleAudit.TargetChannel, roleAudit.TargetExternalID, staffRoleLabel(roleAudit.NewRole)), [][]Button{{CallbackButton("В админку", "admin:home")}})
	}
	text := "Готово."
	if action == "reset" {
		text = fmt.Sprintf("Удалено пропусков: %d. Лайки и блокировки сохранены.", changed)
	}
	if action == "launch" {
		text = "Знакомства запущены в Telegram и MAX 🎓\nУведомления отправляются зарегистрированным участникам."
	}
	return b.adminHome(s.ExternalID, text)
}
