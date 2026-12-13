package maxbot

import (
	"crypto/rand"
	"encoding/hex"
	"studak/internal/logx"
)

// confirm answers a callback once, after the operation has actually succeeded.
func (b *Bot) confirm(text string) {
	if b.callbackID == "" || b.callbackAnswered {
		return
	}
	b.callbackAnswered = true
	if err := b.transport().AnswerCallbackContext(b.context(), b.callbackID, text); err != nil {
		logx.Error("callback answer failed", err)
	}
}

func newActionToken() (string, error) {
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(random[:]), nil
}
