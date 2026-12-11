package crud

import (
	"errors"
	"os"
	"strconv"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"studak/internal/models"
)

const (
	StaffOwner     = "owner"
	StaffAdmin     = "admin"
	StaffModerator = "moderator"
	StaffManage    = "manage_roles"
	StaffModerate  = "moderate"
)

var ErrStaffForbidden = errors.New("staff permission denied")

func validStaffIdentity(channel string, id int64) bool {
	return (channel == "telegram" || channel == "max") && id > 0
}

// ConfiguredOwner preserves the original ADMIN_* allowlists as immutable owners.
func ConfiguredOwner(channel string, id int64) bool {
	if !validStaffIdentity(channel, id) {
		return false
	}
	key := "ADMIN_MAX_IDS"
	if channel == "telegram" {
		key = "ADMIN_TELEGRAM_IDS"
	}
	for _, value := range strings.Split(os.Getenv(key), ",") {
		parsed, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
		if err == nil && parsed == id {
			return true
		}
	}
	return false
}

func StaffRole(db *gorm.DB, channel string, id int64) (string, error) {
	if !validStaffIdentity(channel, id) {
		return "", ErrStaffForbidden
	}
	if ConfiguredOwner(channel, id) {
		return StaffOwner, nil
	}
	var grant models.StaffGrant
	err := db.Where("channel = ? AND external_id = ?", channel, id).Take(&grant).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if grant.Role != StaffOwner && grant.Role != StaffAdmin && grant.Role != StaffModerator {
		return "", nil
	}
	return grant.Role, nil
}

func StaffCan(role, capability string) bool {
	switch capability {
	case StaffManage:
		return role == StaffOwner
	case StaffAdmin:
		return role == StaffOwner || role == StaffAdmin
	case StaffModerate:
		return role == StaffOwner || role == StaffAdmin || role == StaffModerator
	}
	return false
}

// RequireStaffCapability must run in the same transaction as the protected
// mutation, before profile/request locks. Revocation uses the same policy lock.
func RequireStaffCapability(tx *gorm.DB, channel string, id int64, capability string) error {
	var lock models.StaffPolicyLock
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&lock, 1).Error; err != nil {
		return err
	}
	role, err := StaffRole(tx, channel, id)
	if err != nil {
		return err
	}
	if !StaffCan(role, capability) {
		return ErrStaffForbidden
	}
	return nil
}

func ChangeStaffRole(db *gorm.DB, actorChannel string, actorID int64, targetChannel string, targetID int64, role string) (*models.StaffAudit, error) {
	if !validStaffIdentity(targetChannel, targetID) || (role != "" && role != StaffOwner && role != StaffAdmin && role != StaffModerator) {
		return nil, ErrInvalidInput
	}
	var audit models.StaffAudit
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := RequireStaffCapability(tx, actorChannel, actorID, StaffManage); err != nil {
			return err
		}
		if ConfiguredOwner(targetChannel, targetID) {
			return ErrStaffForbidden
		}
		previous, err := StaffRole(tx, targetChannel, targetID)
		if err != nil {
			return err
		}
		if previous == role {
			return ErrAlreadyExists
		}
		grant := models.StaffGrant{Channel: targetChannel, ExternalID: targetID, Role: role}
		if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "channel"}, {Name: "external_id"}}, DoUpdates: clause.AssignmentColumns([]string{"role", "updated_at"})}).Create(&grant).Error; err != nil {
			return err
		}
		audit = models.StaffAudit{ActorChannel: actorChannel, ActorExternalID: actorID, TargetChannel: targetChannel, TargetExternalID: targetID, PreviousRole: previous, NewRole: role}
		return tx.Create(&audit).Error
	})
	return &audit, err
}
