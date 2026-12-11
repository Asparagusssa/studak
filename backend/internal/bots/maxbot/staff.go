package maxbot

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"

	"gorm.io/gorm"
	"studak/internal/crud"
	"studak/internal/models"
)

func (b *Bot) hasStaffAccess(id int64) bool {
	if crud.ConfiguredOwner(b.channel(), id) {
		return true
	}
	if b.DB == nil {
		return false
	}
	role, err := crud.StaffRole(b.DB, b.channel(), id)
	return err == nil && crud.StaffCan(role, crud.StaffModerate)
}

func staffRoleLabel(role string) string {
	switch role {
	case crud.StaffOwner:
		return "владелец"
	case crud.StaffAdmin:
		return "администратор"
	case crud.StaffModerator:
		return "модератор"
	}
	return "без доступа"
}

func staffRoleCode(role string) string {
	switch role {
	case crud.StaffOwner:
		return "own"
	case crud.StaffAdmin:
		return "adm"
	case crud.StaffModerator:
		return "mod"
	}
	return "off"
}

func staffRoleFromCode(code string) (string, bool) {
	switch code {
	case "own":
		return crud.StaffOwner, true
	case "adm":
		return crud.StaffAdmin, true
	case "mod":
		return crud.StaffModerator, true
	case "off":
		return "", true
	}
	return "", false
}

func (b *Bot) clearAdminPending(s *models.BotSession) error {
	return b.DB.Model(s).Updates(map[string]any{"admin_token": "", "admin_action": "", "admin_target": 0}).Error
}

func (b *Bot) prepareAdminAction(s *models.BotSession, action string, target uint, text string) error {
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return err
	}
	token := hex.EncodeToString(random[:])
	if err := b.DB.Model(s).Updates(map[string]any{"admin_token": token, "admin_action": action, "admin_target": target}).Error; err != nil {
		return err
	}
	return b.send(s.ExternalID, text, [][]Button{{CallbackButton("Подтвердить", "admin:confirm:"+token), CallbackButton("Отмена", "admin:cancel")}})
}

// staffCommand never changes the registration step or draft fields.
func (b *Bot) staffCommand(s *models.BotSession, text string) error {
	role, err := crud.StaffRole(b.DB, b.channel(), s.ExternalID)
	if err != nil {
		return err
	}
	if !crud.StaffCan(role, crud.StaffManage) {
		return b.send(s.ExternalID, "Менять роли может только владелец.", nil)
	}
	parts := strings.Fields(text)
	if len(parts) != 4 {
		return b.send(s.ExternalID, "Для назначения или отзыва прав:\n/staff telegram 123456 moderator\n/staff max 123456 admin\nРоли: owner, admin, moderator. Отзыв: revoke.\nID участник может узнать командой /id. Каждое изменение требует подтверждения.", [][]Button{{CallbackButton("Роли и доступ", "admin:staff")}})
	}
	channel := strings.ToLower(parts[1])
	id, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil || id <= 0 || (channel != "telegram" && channel != "max") {
		return b.send(s.ExternalID, "Укажи telegram или max и положительный числовой ID аккаунта.", nil)
	}
	next := strings.ToLower(parts[3])
	if next == "revoke" {
		next = ""
	}
	if next != "" && next != crud.StaffOwner && next != crud.StaffAdmin && next != crud.StaffModerator {
		return b.send(s.ExternalID, "Допустимые роли: owner, admin, moderator; revoke — отозвать доступ.", nil)
	}
	if crud.ConfiguredOwner(channel, id) {
		return b.send(s.ExternalID, "Владелец из настроек защищён: его роль нельзя изменить или отозвать через бота.", nil)
	}
	previous, err := crud.StaffRole(b.DB, channel, id)
	if err != nil {
		return err
	}
	if previous == next {
		return b.send(s.ExternalID, "У этого аккаунта уже выбранные права.", nil)
	}
	code := "tg"
	if channel == "max" {
		code = "max"
	}
	action := "role_" + code + "_" + staffRoleCode(next) + "_" + staffRoleCode(previous)
	return b.prepareAdminAction(s, action, uint(id), fmt.Sprintf("Изменить права аккаунта %s · %d?\nСейчас: %s\nПосле подтверждения: %s\n\nПрава относятся только к выбранному мессенджеру. Действие будет записано в журнал.", channel, id, staffRoleLabel(previous), staffRoleLabel(next)))
}

func (b *Bot) applyStaffRole(tx *gorm.DB, actor int64, action string, target uint) (*models.StaffAudit, error) {
	if err := crud.RequireStaffCapability(tx, b.channel(), actor, crud.StaffManage); err != nil {
		return nil, err
	}
	parts := strings.Split(action, "_")
	if len(parts) != 4 || parts[0] != "role" || target == 0 || uint64(target) > uint64(1<<63-1) {
		return nil, crud.ErrNotFound
	}
	channel := "telegram"
	if parts[1] == "max" {
		channel = "max"
	} else if parts[1] != "tg" {
		return nil, crud.ErrNotFound
	}
	next, ok := staffRoleFromCode(parts[2])
	if !ok {
		return nil, crud.ErrNotFound
	}
	expected, ok := staffRoleFromCode(parts[3])
	if !ok {
		return nil, crud.ErrNotFound
	}
	current, err := crud.StaffRole(tx, channel, int64(target))
	if err != nil {
		return nil, err
	}
	if current != expected {
		return nil, crud.ErrAlreadyExists
	}
	return crud.ChangeStaffRole(tx, b.channel(), actor, channel, int64(target), next)
}

func (b *Bot) staffHome(id int64, journal bool, arg string) error {
	role, err := crud.StaffRole(b.DB, b.channel(), id)
	if err != nil {
		return err
	}
	if role != crud.StaffOwner {
		return crud.ErrStaffForbidden
	}
	offset, _ := strconv.Atoi(arg)
	if offset < 0 || offset > 1000000 {
		offset = 0
	}
	const page = 8
	text := "Команда\nВладелец — роли, администрирование и проверка учёбы.\nАдминистратор — администрирование и проверка учёбы.\nМодератор — только проверка учёбы.\n\nПрава действуют отдельно для Telegram и MAX. Владельцы из настроек защищены.\n\nНазначенные роли:\n"
	var rows [][]Button
	if journal {
		var audits []models.StaffAudit
		if err := b.DB.Order("created_at DESC, id DESC").Offset(offset).Limit(page + 1).Find(&audits).Error; err != nil {
			return err
		}
		text = "Журнал изменений ролей (UTC)\n"
		for _, a := range audits[:min(page, len(audits))] {
			text += fmt.Sprintf("\n%s\n%s · %d → %s · %d\n%s → %s\n", a.CreatedAt.UTC().Format("02.01.2006 15:04:05"), a.ActorChannel, a.ActorExternalID, a.TargetChannel, a.TargetExternalID, staffRoleLabel(a.PreviousRole), staffRoleLabel(a.NewRole))
		}
		if len(audits) == 0 {
			text += "Изменений пока нет."
		}
		var nav []Button
		if offset > 0 {
			nav = append(nav, CallbackButton("← Назад", fmt.Sprintf("admin:stafflog:%d", max(0, offset-page))))
		}
		if len(audits) > page {
			nav = append(nav, CallbackButton("Дальше →", fmt.Sprintf("admin:stafflog:%d", offset+page)))
		}
		if len(nav) > 0 {
			rows = append(rows, nav)
		}
	} else {
		var grants []models.StaffGrant
		if err := b.DB.Where("role <> ?", "").Order("channel, external_id").Offset(offset).Limit(page + 1).Find(&grants).Error; err != nil {
			return err
		}
		for _, g := range grants[:min(page, len(grants))] {
			text += fmt.Sprintf("%s · %d — %s\n", g.Channel, g.ExternalID, staffRoleLabel(g.Role))
			code := "tg"
			if g.Channel == "max" {
				code = "max"
			}
			rows = append(rows, []Button{CallbackButton(fmt.Sprintf("%s · %d — %s", g.Channel, g.ExternalID, staffRoleLabel(g.Role)), fmt.Sprintf("admin:staffuser:%s:%d", code, g.ExternalID))})
		}
		if len(grants) == 0 {
			text += "Пока нет."
		}
		rows = append(rows, []Button{CallbackButton("Добавить участника", "admin:staffadd")})
		if len(grants) > page {
			rows = append(rows, []Button{CallbackButton("Дальше →", fmt.Sprintf("admin:staff:%d", offset+page))})
		}
		if offset > 0 {
			rows = append(rows, []Button{CallbackButton("← Назад", fmt.Sprintf("admin:staff:%d", max(0, offset-page)))})
		}
	}
	rows = append(rows, []Button{CallbackButton("В админку", "admin:home")})
	return b.send(id, text, rows)
}

func (b *Bot) onStaffAdmin(s *models.BotSession, action, arg string) error {
	switch action {
	case "staff", "stafflog":
		if err := b.clearAdminPending(s); err != nil {
			return err
		}
		return b.staffHome(s.ExternalID, action == "stafflog", arg)
	case "staffadd":
		if err := b.DB.Model(s).Updates(map[string]any{"admin_action": "staff_platform", "admin_token": "", "admin_target": 0}).Error; err != nil {
			return err
		}
		return b.send(s.ExternalID, "Выбери мессенджер нового участника команды.", [][]Button{{CallbackButton("Telegram", "admin:staffplatform:tg"), CallbackButton("MAX", "admin:staffplatform:max")}, {CallbackButton("Отмена", "admin:cancel")}})
	case "staffplatform":
		if s.AdminAction != "staff_platform" || (arg != "tg" && arg != "max") {
			return b.send(s.ExternalID, "Этот шаг уже завершён. Открой «Команда» заново.", [][]Button{{CallbackButton("Команда", "admin:staff")}})
		}
		if err := b.DB.Model(s).Updates(map[string]any{"admin_action": "staff_" + arg + "_id", "admin_target": 0, "admin_token": ""}).Error; err != nil {
			return err
		}
		return b.send(s.ExternalID, "Отправь числовой ID аккаунта участника. Его можно узнать командой /id в выбранном боте.\n/menu отменяет добавление.", [][]Button{{CallbackButton("Отмена", "admin:cancel")}})
	case "staffuser":
		parts := strings.Split(arg, ":")
		if len(parts) != 2 {
			return b.staffHome(s.ExternalID, false, "")
		}
		id, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil || id <= 0 || (parts[0] != "tg" && parts[0] != "max") {
			return b.staffHome(s.ExternalID, false, "")
		}
		return b.staffChooseRole(s, parts[0], id)
	case "staffrole":
		parts := strings.Split(arg, ":")
		if len(parts) != 3 {
			return b.send(s.ExternalID, "Выбор роли устарел.", nil)
		}
		id, err := strconv.ParseInt(parts[1], 10, 64)
		role, ok := staffRoleFromCode(parts[2])
		if err != nil || id <= 0 || !ok || (parts[0] != "tg" && parts[0] != "max") || s.AdminAction != "staff_"+parts[0]+"_role" || s.AdminTarget != uint(id) {
			return b.send(s.ExternalID, "Выбор роли устарел. Открой участника заново.", [][]Button{{CallbackButton("Команда", "admin:staff")}})
		}
		channel := "telegram"
		if parts[0] == "max" {
			channel = "max"
		}
		if role == "" {
			role = "revoke"
		}
		return b.staffCommand(s, fmt.Sprintf("/staff %s %d %s", channel, id, role))
	default:
		return b.staffHome(s.ExternalID, false, "")
	}
}

func (b *Bot) staffChooseRole(s *models.BotSession, code string, id int64) error {
	channel := "telegram"
	if code == "max" {
		channel = "max"
	}
	if crud.ConfiguredOwner(channel, id) {
		return b.send(s.ExternalID, "Владелец из настроек защищён: его роль нельзя изменить или отозвать через бота.", [][]Button{{CallbackButton("Команда", "admin:staff")}})
	}
	current, err := crud.StaffRole(b.DB, channel, id)
	if err != nil {
		return err
	}
	if err := b.DB.Model(s).Updates(map[string]any{"admin_action": "staff_" + code + "_role", "admin_target": uint(id), "admin_token": ""}).Error; err != nil {
		return err
	}
	rows := [][]Button{}
	for _, role := range []string{crud.StaffModerator, crud.StaffAdmin, crud.StaffOwner, ""} {
		if current == role {
			continue
		}
		label := staffRoleLabel(role)
		if role == "" {
			label = "Отозвать доступ"
		}
		rows = append(rows, []Button{CallbackButton(label, fmt.Sprintf("admin:staffrole:%s:%d:%s", code, id, staffRoleCode(role)))})
	}
	rows = append(rows, []Button{CallbackButton("Отмена", "admin:cancel")})
	return b.send(s.ExternalID, fmt.Sprintf("%s · %d\nСейчас: %s\nВыбери новые права. Изменение потребует подтверждения.", channel, id, staffRoleLabel(current)), rows)
}

func (b *Bot) staffInput(s *models.BotSession, text string) (bool, error) {
	if s.AdminAction != "staff_tg_id" && s.AdminAction != "staff_max_id" {
		return false, nil
	}
	role, err := crud.StaffRole(b.DB, b.channel(), s.ExternalID)
	if err != nil {
		return true, err
	}
	if role != crud.StaffOwner {
		return true, b.send(s.ExternalID, "Права владельца больше недоступны. Добавление отменено.", nil)
	}
	id, err := strconv.ParseInt(strings.TrimSpace(text), 10, 64)
	if err != nil || id <= 0 {
		return true, b.send(s.ExternalID, "Нужен положительный числовой ID аккаунта. /menu отменяет добавление.", [][]Button{{CallbackButton("Отмена", "admin:cancel")}})
	}
	code := "tg"
	if s.AdminAction == "staff_max_id" {
		code = "max"
	}
	return true, b.staffChooseRole(s, code, id)
}
