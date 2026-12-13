package crud

import (
	"crypto/rand"
	"encoding/hex"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"studak/internal/models"
)

func EnsureInviteCode(db *gorm.DB, id uint) (string, error) {
	var code string
	err := db.Transaction(func(tx *gorm.DB) error {
		var user models.User
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&user, id).Error; err != nil {
			return wrapNotFound(err)
		}
		if user.Banned {
			return ErrBanned
		}
		code = user.InviteCode
		if code != "" {
			return nil
		}
		var bytes [8]byte
		if _, err := rand.Read(bytes[:]); err != nil {
			return err
		}
		code = hex.EncodeToString(bytes[:])
		return tx.Model(&user).Update("invite_code", code).Error
	})
	return code, err
}
func ReferrerByCode(db *gorm.DB, code, channel string, externalID int64) (*models.User, error) {
	if len(code) != 16 {
		return nil, ErrNotFound
	}
	if _, err := hex.DecodeString(code); err != nil {
		return nil, ErrNotFound
	}
	var user models.User
	if err := db.Where("invite_code = ? AND banned = ?", code, false).First(&user).Error; err != nil {
		return nil, wrapNotFound(err)
	}
	if user.Platform() != channel {
		return nil, ErrNotFound
	}
	if (channel == "telegram" && user.TelegramID != nil && *user.TelegramID == externalID) || (channel == "max" && user.MaxID != nil && *user.MaxID == externalID) {
		return nil, ErrNotFound
	}
	return &user, nil
}
func RecordReferral(db *gorm.DB, invitee *models.User, referrerID *uint) error {
	if referrerID == nil || *referrerID == invitee.ID {
		return nil
	}
	var referrer models.User
	if err := db.Where("id = ? AND banned = ?", *referrerID, false).First(&referrer).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil
		}
		return err
	}
	channel := invitee.Platform()
	if referrer.Platform() != channel {
		return nil
	}
	var external int64
	switch channel {
	case "telegram":
		external = *invitee.TelegramID
	case "max":
		external = *invitee.MaxID
	default:
		return nil
	}
	return db.Clauses(clause.OnConflict{DoNothing: true}).Create(&models.Referral{Channel: channel, ExternalID: external, ReferrerID: referrerID, InviteeID: &invitee.ID}).Error
}
func ReferralCount(db *gorm.DB, id uint) (int64, error) {
	var count int64
	err := db.Model(&models.Referral{}).Where("referrer_id = ?", id).Where("NOT EXISTS (SELECT 1 FROM users WHERE users.id = referrals.invitee_id AND users.banned = ?)", true).Count(&count).Error
	return count, err
}
