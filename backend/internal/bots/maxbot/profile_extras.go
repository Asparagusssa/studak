package maxbot

import (
	"fmt"
	"strings"
	"studak/internal/crud"
	"studak/internal/models"
)

const stepInterests = "interests"
const stepGoal = "goal"

func (b *Bot) beginInterests(s *models.BotSession) error {
	s.Step = stepInterests
	if err := b.saveSession(s); err != nil {
		return err
	}
	return b.askInterests(s, "")
}
func (b *Bot) askInterests(s *models.BotSession, intro string) error {
	rows := [][]Button{}
	selected := map[string]bool{}
	for _, tag := range s.DraftInterests {
		selected[tag] = true
	}
	for i := 0; i < len(crud.InterestOrder); i += 2 {
		row := []Button{}
		for _, tag := range crud.InterestOrder[i:min(i+2, len(crud.InterestOrder))] {
			label := crud.InterestLabels[tag]
			if selected[tag] {
				label = "✓ " + label
			}
			row = append(row, CallbackButton(label, "interest:"+tag))
		}
		rows = append(rows, row)
	}
	rows = append(rows, []Button{CallbackButton("Готово · продолжить", "interest:done")})
	secondary := []Button{CallbackButton("Не указывать", "interest:skip")}
	text := fmt.Sprintf("Выбери до 5 интересов · выбрано %d. Это необязательно. Общие интересы будут видны на карточке.", len(s.DraftInterests))
	if s.Step == stepInterests {
		secondary = append(secondary, CallbackButton("← Назад", "wizard:back:"+stepInterests))
		text = b.onboardingPrompt(7, text)
	} else {
		secondary = append(secondary, CallbackButton("Назад", "edit:home"))
	}
	rows = append(rows, secondary)
	return b.send(s.ExternalID, withIntro(intro, text), rows)
}
func (b *Bot) interestChoice(s *models.BotSession, arg string) error {
	if s.Step != stepInterests && s.Step != "edit_interests" {
		return b.resume(s, staleButtonText)
	}
	if arg == "done" || arg == "skip" {
		if arg == "skip" {
			s.DraftInterests = []string{}
		}
		if s.Step == "edit_interests" {
			u, err := b.appUser(s)
			if err != nil {
				return err
			}
			u, err = crud.UpdateUser(b.DB, u.ID, crud.UpdateUserInput{Interests: &s.DraftInterests})
			if err != nil {
				return err
			}
			s.Step = stepMenu
			if err := b.saveSession(s); err != nil {
				return err
			}
			b.confirm("Интересы сохранены")
			return b.sendOwn(s, u, "Интересы сохранены")
		}
		s.Step = stepGoal
		if err := b.saveSession(s); err != nil {
			return err
		}
		return b.askGoal(s)
	}
	if crud.InterestLabels[arg] == "" {
		return b.askInterests(s, "")
	}
	found := -1
	for i, tag := range s.DraftInterests {
		if tag == arg {
			found = i
		}
	}
	if found >= 0 {
		s.DraftInterests = append(s.DraftInterests[:found], s.DraftInterests[found+1:]...)
	} else {
		if len(s.DraftInterests) >= 5 {
			b.confirm("Можно выбрать до пяти интересов")
			return b.askInterests(s, "")
		}
		s.DraftInterests = append(s.DraftInterests, arg)
	}
	if err := b.saveSession(s); err != nil {
		return err
	}
	return b.askInterests(s, "")
}
func (b *Bot) askGoal(s *models.BotSession) error {
	rows := [][]Button{}
	for _, goal := range []string{"relationship", "friendship", "chat"} {
		rows = append(rows, []Button{CallbackButton(crud.GoalLabels[goal], "goal:"+goal)})
	}
	rows = append(rows, []Button{CallbackButton("Не указывать", "goal:skip")})
	text := "Что ты ищешь? Это необязательно и не ограничивает выдачу анкет."
	if s.Step == stepGoal {
		text = b.onboardingPrompt(8, text)
		rows = wizardButtons(stepGoal, rows)
	} else {
		rows = append(rows, []Button{CallbackButton("Назад", "edit:home")})
	}
	return b.send(s.ExternalID, text, rows)
}
func (b *Bot) goalChoice(s *models.BotSession, arg string) error {
	if s.Step != stepGoal && s.Step != "edit_goal" {
		return b.resume(s, staleButtonText)
	}
	if arg == "skip" {
		arg = ""
	} else if crud.GoalLabels[arg] == "" {
		return b.askGoal(s)
	}
	s.DraftGoal = arg
	if s.Step == "edit_goal" {
		u, err := b.appUser(s)
		if err != nil {
			return err
		}
		u, err = crud.UpdateUser(b.DB, u.ID, crud.UpdateUserInput{Goal: &arg})
		if err != nil {
			return err
		}
		s.Step = stepMenu
		if err := b.saveSession(s); err != nil {
			return err
		}
		b.confirm("Цель знакомства сохранена")
		return b.sendOwn(s, u, "Изменения сохранены")
	}
	s.Step = stepBio
	if err := b.saveSession(s); err != nil {
		return err
	}
	return b.askBio(s.ExternalID, "")
}
func commonInterests(a, b []string) string {
	seen := map[string]bool{}
	for _, tag := range a {
		seen[tag] = true
	}
	names := []string{}
	for _, tag := range b {
		if seen[tag] {
			names = append(names, crud.InterestLabels[tag])
		}
	}
	return strings.Join(names, ", ")
}

func nameButtons(s *models.BotSession) [][]Button {
	if s.SuggestedName == "" {
		return nil
	}
	label := []rune(s.SuggestedName)
	if len(label) > 25 {
		label = append(label[:24], '…')
	}
	return [][]Button{{CallbackButton("Использовать «"+string(label)+"»", "name:use")}}
}
func (b *Bot) acceptName(s *models.BotSession, text string) error {
	text = strings.TrimSpace(text)
	if text == "" || len([]rune(text)) > 100 {
		return b.send(s.ExternalID, "Напиши имя для анкеты (до 100 символов).", nameButtons(s))
	}
	s.DraftName = text
	s.Step = stepAge
	if err := b.saveSession(s); err != nil {
		return err
	}
	return b.send(s.ExternalID, b.onboardingPrompt(2, "Сколько тебе лет? Напиши число, например 20."), wizardButtons(stepAge, nil))
}
func (b *Bot) rememberSuggestedName(u Update) error {
	var actor *User
	switch u.UpdateType {
	case "message_created":
		if u.Message != nil {
			actor = &u.Message.Sender
		}
	case "message_callback":
		if u.Callback != nil {
			actor = &u.Callback.User
		}
	case "bot_started":
		actor = u.User
	}
	if actor == nil || actor.IsBot || actor.UserID <= 0 {
		return nil
	}
	name := strings.Join(strings.Fields(actor.DisplayName()), " ")
	if name == "" {
		return nil
	}
	runes := []rune(name)
	if len(runes) > 100 {
		name = string(runes[:100])
	}
	s, err := b.session(actor.UserID)
	if err != nil {
		return err
	}
	if s.SuggestedName == name {
		return nil
	}
	return b.DB.Model(s).Update("suggested_name", name).Error
}
