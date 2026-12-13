package telegrambot

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"studak/internal/bots/maxbot"
)

func (c *Client) DeleteFormInputContext(ctx context.Context, id int64, body maxbot.Body) error {
	parts := strings.Split(body.Mid, ":")
	if len(parts) != 3 || parts[0] != "tg" {
		return errors.New("invalid Telegram form input reference")
	}
	chat, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || chat != id || id <= 0 {
		return errors.New("invalid Telegram form input owner")
	}
	mid, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil || mid <= 0 {
		return errors.New("invalid Telegram form input message")
	}
	err = c.removeScreenMessage(ctx, id, parts[2])
	var failure *apiError
	if errors.As(err, &failure) && failure.DeleteDenied {
		return nil
	}
	return err
}

var _ maxbot.FormInputCleaner = (*Client)(nil)
