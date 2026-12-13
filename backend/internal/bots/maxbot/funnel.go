package maxbot

import (
	"fmt"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"strings"
	"studak/internal/models"
)

var funnelStages = []string{"started", "name", "age", "gender", "who", "university", "search", "interests", "goal", "bio", "contact", "photo_step", "photo_added", "published"}
var funnelLabels = []string{"Начали регистрацию", "Указали имя", "Указали возраст", "Указали пол", "Выбрали, кого искать", "Выбрали вуз/колледж", "Настроили поиск", "Прошли выбор интересов", "Прошли выбор цели", "Прошли описание", "Подтвердили контакт MAX", "Дошли до загрузки фото", "Добавили фото", "Опубликовали анкету"}

func (b *Bot) recordFunnel(tx *gorm.DB, s *models.BotSession, stages ...string) error {
	for _, stage := range stages {
		index := -1
		for i, key := range funnelStages {
			if key == stage {
				index = i
				break
			}
		}
		if index < 0 {
			continue
		}
		bit := int64(1) << index
		if s.FunnelMask&bit != 0 {
			continue
		}
		updated := tx.Model(&models.BotSession{}).Where("id = ? AND (funnel_mask & ?) = 0", s.ID, bit).Update("funnel_mask", gorm.Expr("funnel_mask | ?", bit))
		if updated.Error != nil {
			return updated.Error
		}
		if updated.RowsAffected > 0 {
			counter := models.RegistrationCounter{Channel: s.Channel, Stage: stage, Count: 1}
			if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "channel"}, {Name: "stage"}}, DoUpdates: clause.Assignments(map[string]any{"count": gorm.Expr("registration_counters.count + 1")})}).Create(&counter).Error; err != nil {
				return err
			}
		}
		s.FunnelMask |= bit
	}
	return nil
}
func (b *Bot) sessionFunnel(tx *gorm.DB, s *models.BotSession) error {
	if s.UserID != nil {
		return nil
	}
	stage := map[string]string{stepName: "started", stepAge: "name", stepGender: "age", stepWho: "gender", stepUniversity: "who", stepSearchMode: "university", stepPreferred: "university", stepInterests: "search", stepGoal: "interests", stepBio: "goal", stepRegistrationContact: "bio", stepPhoto: "photo_step", stepPreview: "photo_added"}[s.Step]
	if stage == "" {
		return nil
	}
	stages := []string{stage}
	if s.Step == stepPhoto {
		stages = append(stages, "bio")
		if b.channel() == channelMax {
			stages = append(stages, "contact")
		}
		if len(s.DraftPhotos) > 0 || s.DraftPhoto != "" {
			stages = append(stages, "photo_added")
		}
	}
	return b.recordFunnel(tx, s, stages...)
}
func (b *Bot) adminFunnel(id int64) error {
	var rows []models.RegistrationCounter
	if err := b.DB.Find(&rows).Error; err != nil {
		return err
	}
	counts := map[string]map[string]int64{"telegram": {}, "max": {}}
	for _, r := range rows {
		if counts[r.Channel] != nil {
			counts[r.Channel][r.Stage] = r.Count
		}
	}
	var text strings.Builder
	text.WriteString("Этапы регистрации\nСчётчики с момента включения статистики. Старые регистрации не добавлены задним числом. Повторный вход в тот же черновик не увеличивает счётчик.\n")
	for _, channel := range []string{"telegram", "max"} {
		fmt.Fprintf(&text, "\n%s\n", channel)
		for i, stage := range funnelStages {
			if stage == "contact" && channel != "max" {
				continue
			}
			fmt.Fprintf(&text, "%s: %d\n", funnelLabels[i], counts[channel][stage])
		}
	}
	return b.send(id, text.String(), [][]Button{{CallbackButton("Обновить", "admin:funnel"), CallbackButton("В админку", "admin:home")}})
}
