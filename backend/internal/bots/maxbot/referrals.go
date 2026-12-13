package maxbot

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"studak/internal/crud"
	"studak/internal/models"
	"time"
)

const referralPromise = "Бонусы появятся после запуска и будут зависеть от количества приглашённых друзей."

func (b *Bot) captureReferral(id int64, payload string) error {
	if !strings.HasPrefix(payload, "ref_") {
		return nil
	}
	if _, err := b.lookupUser(id); err == nil {
		return nil
	} else if !errors.Is(err, crud.ErrNotFound) {
		return err
	}
	referrer, err := crud.ReferrerByCode(b.DB, strings.TrimPrefix(payload, "ref_"), b.channel(), id)
	if errors.Is(err, crud.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	s, err := b.session(id)
	if err != nil {
		return err
	}
	if s.ReferredByID != nil {
		return nil
	}
	return b.DB.Model(s).Where("referred_by_id IS NULL").Update("referred_by_id", referrer.ID).Error
}
func (b *Bot) showInvite(s *models.BotSession) error {
	user, err := b.appUser(s)
	if errors.Is(err, crud.ErrNotFound) {
		return b.onStart(s.ExternalID, "")
	}
	if err != nil {
		return err
	}
	username := strings.TrimPrefix(strings.TrimSpace(b.Username), "@")
	if username == "" {
		return b.send(s.ExternalID, "Ссылка приглашения временно недоступна. Попробуй позже.", menuKeyboard())
	}
	code, err := crud.EnsureInviteCode(b.DB, user.ID)
	if err != nil {
		return err
	}
	count, err := crud.ReferralCount(b.DB, user.ID)
	if err != nil {
		return err
	}
	host := "https://max.ru/"
	if b.channel() == "telegram" {
		host = "https://t.me/"
	}
	link := host + url.PathEscape(username) + "?start=ref_" + code
	intro := fmt.Sprintf("По твоей ссылке завершили регистрацию: %d.\n%s\n\nПерешли следующее сообщение друзьям. Приглашение засчитается после публикации анкеты нового пользователя.", count, referralPromise)
	if err := b.send(s.ExternalID, intro, [][]Button{{CallbackButton("В меню", "menu:home")}}); err != nil {
		return err
	}
	ad := "Студак 🎓\nЗнакомься со студентами вузов и колледжей Удмуртии!\n\nСоздай анкету с фото, находи интересных людей и получай контакт после взаимной симпатии. Можно искать в своём учебном заведении или в других.\n\n" + referralPromise
	rows := [][]Button{{{Type: "link", Text: "Открыть Студак", URL: link}}}
	if b.channel() == "telegram" {
		rows = append(rows, []Button{{Type: "link", Text: "Переслать друзьям", URL: "https://t.me/share/url?url=" + url.QueryEscape(link) + "&text=" + url.QueryEscape(ad)}})
	} else {
		rows = append(rows, []Button{{Type: "clipboard", Text: "Скопировать приглашение", Payload: ad + "\n\n" + link}})
	}
	return b.sendHistory(s.ExternalID, ad+"\n\n"+link, rows)
}

func (b *Bot) emptyFeed(s *models.BotSession, userID uint) error {
	status, err := crud.GetFeedStatus(b.DB, userID)
	if err != nil {
		return err
	}
	text := "Новых анкет пока нет. Выдача учитывает выбранные вузы, пол и разницу в возрасте до двух лет. Попробуй расширить поиск."
	if status.Matching > 0 {
		text = "Ты уже оценил подходящие анкеты. Загляни позже или расширь поиск."
	}
	if status.NextSkipEnds != nil {
		minutes := max(1, int(time.Until(*status.NextSkipEnds).Minutes())+1)
		text += fmt.Sprintf("\nБлижайший срок скрытия пропущенной анкеты закончится примерно через %d мин.", minutes)
	}
	text += "\n\nПригласи друзей — так в Студаке появится больше анкет. " + referralPromise
	return b.send(s.ExternalID, text, withUndo(s, [][]Button{
		{CallbackButton("Пригласить друзей", "menu:invite")},
		{CallbackButton("Где искать", "menu:filter"), CallbackButton("Кого искать", "menu:who")},
		{CallbackButton("Проверить ещё раз", "menu:feed"), CallbackButton("В меню", "menu:home")},
	}))
}
