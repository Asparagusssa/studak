package crud

import (
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"strings"
	"studak/internal/models"
	"unicode/utf8"
)

func ValidReportReason(reason string) bool {
	switch reason {
	case "spam", "photo", "abuse", "other":
		return true
	}
	return false
}

// SubmitReport stores the complaint and hides the pair in the same transaction.
func SubmitReport(db *gorm.DB, owner, peer uint, channel, reason, details string) (*models.Report, error) {
	details = strings.TrimSpace(details)
	if owner == peer || !ValidReportReason(reason) || utf8.RuneCountInString(details) > 1000 || (reason == "other" && details == "") {
		return nil, ErrInvalidInput
	}
	var report models.Report
	err := db.Transaction(func(tx *gorm.DB) error {
		users, err := lockUserPair(tx, owner, peer)
		if err != nil {
			return err
		}
		for _, u := range users {
			if u.Platform() != channel || u.Banned {
				return ErrNotFound
			}
		}
		report = models.Report{Channel: channel, ReporterID: &owner, TargetID: &peer, Reason: reason, Details: details, Status: "open"}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&report).Error; err != nil {
			return err
		}
		if err := BlockUser(tx, owner, peer); err != nil {
			return err
		}
		return tx.Where("reporter_id = ? AND target_id = ? AND status = ?", owner, peer, "open").First(&report).Error
	})
	return &report, err
}
func OpenReportCount(db *gorm.DB, channel string) (int64, error) {
	var n int64
	err := db.Model(&models.Report{}).Where("channel = ? AND status = ?", channel, "open").Count(&n).Error
	return n, err
}
func AdminReports(db *gorm.DB, channel string, offset, limit int) ([]models.Report, error) {
	var rows []models.Report
	err := db.Where("channel = ? AND status = ?", channel, "open").Preload("Target").Order("id DESC").Offset(offset).Limit(limit).Find(&rows).Error
	return rows, err
}
func AdminReport(db *gorm.DB, channel string, id uint) (*models.Report, error) {
	var r models.Report
	err := db.Where("channel = ? AND id = ?", channel, id).Preload("Target.MyUniversity").First(&r).Error
	return &r, wrapNotFound(err)
}
func CloseReport(db *gorm.DB, channel string, id uint) error {
	r := db.Model(&models.Report{}).Where("channel = ? AND id = ? AND status = ?", channel, id, "open").Update("status", "closed")
	if r.Error != nil {
		return r.Error
	}
	if r.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}
