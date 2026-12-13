package maxbot

import (
	"context"
	"studak/internal/logx"
)

// FormInputCleaner removes only the authenticated user's just-processed input.
// MAX deliberately does not implement it: its API cannot delete user messages in a dialog.
type FormInputCleaner interface {
	DeleteFormInputContext(context.Context, int64, Body) error
}

func (b *Bot) cleanFormInput(id int64, body Body) {
	cleaner, ok := b.transport().(FormInputCleaner)
	if !ok || body.Mid == "" {
		return
	}
	// Cleanup is cosmetic and must never turn a saved answer into a failed webhook.
	if err := cleaner.DeleteFormInputContext(b.context(), id, body); err != nil {
		logx.Error("registration input cleanup failed", err)
	}
}
