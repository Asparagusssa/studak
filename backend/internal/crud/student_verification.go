package crud

import (
	"errors"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"studak/internal/models"
)

type StudentVerificationReview struct {
	ReviewerChannel    string
	ReviewerExternalID int64
	Approved           bool
	Reason             string
	// Staff handlers recheck their durable grant inside the same transaction.
	// This runs before user/request locks to keep the staff lock order consistent.
	Authorize func(*gorm.DB) error
}

func verificationUser(tx *gorm.DB, id uint) (*models.User, error) {
	var user models.User
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&user, id).Error; err != nil {
		return nil, wrapNotFound(err)
	}
	if user.Banned {
		return nil, ErrBanned
	}
	return &user, nil
}

// expectedUniversityID binds a preview to the institution it actually depicted.
func SubmitStudentVerification(db *gorm.DB, userID uint, channel, proofToken string, expectedUniversityID ...uint) (*models.StudentVerificationRequest, error) {
	proofToken = strings.TrimSpace(proofToken)
	if (channel != "max" && channel != "telegram") || proofToken == "" || len(proofToken) > 4096 || len(expectedUniversityID) > 1 {
		return nil, ErrInvalidInput
	}
	var request models.StudentVerificationRequest
	err := db.Transaction(func(tx *gorm.DB) error {
		user, err := verificationUser(tx, userID)
		if err != nil {
			return err
		}
		if user.Platform() != channel {
			return ErrNotFound
		}
		if user.MyUniversityID == nil || *user.MyUniversityID == 0 {
			return invalid("university is required for verification")
		}
		if len(expectedUniversityID) == 1 && expectedUniversityID[0] != *user.MyUniversityID {
			return ErrNotFound
		}
		if user.IsStudentVerified() {
			return ErrAlreadyExists
		}
		var count int64
		if err := tx.Model(&models.StudentVerificationRequest{}).Where("user_id = ? AND status = ?", userID, models.VerificationPending).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return ErrAlreadyExists
		}
		request = models.StudentVerificationRequest{UserID: userID, UniversityID: *user.MyUniversityID, Channel: channel, ProofToken: proofToken, Status: models.VerificationPending}
		if err := tx.Create(&request).Error; err != nil {
			if errors.Is(err, gorm.ErrDuplicatedKey) || isUniqueViolation(err) {
				return ErrAlreadyExists
			}
			return err
		}
		return clearVerificationPreview(tx, userID)
	})
	return &request, err
}

func GetStudentVerificationRequest(db *gorm.DB, id uint) (*models.StudentVerificationRequest, error) {
	var request models.StudentVerificationRequest
	if err := db.First(&request, id).Error; err != nil {
		return nil, wrapNotFound(err)
	}
	return &request, nil
}

func FindCurrentStudentVerification(db *gorm.DB, userID uint) (*models.StudentVerificationRequest, error) {
	var request models.StudentVerificationRequest
	if err := db.Where("user_id = ?", userID).Order("id DESC").First(&request).Error; err != nil {
		return nil, wrapNotFound(err)
	}
	return &request, nil
}

func ListPendingStudentVerifications(db *gorm.DB, channel string, offset, limit int) ([]models.StudentVerificationRequest, error) {
	query, err := pendingVerifications(db, channel)
	if err != nil {
		return nil, err
	}
	if offset < 0 || limit < 1 || limit > 100 {
		return nil, ErrInvalidInput
	}
	requests := []models.StudentVerificationRequest{}
	err = query.Order("created_at,id").Offset(offset).Limit(limit).Find(&requests).Error
	return requests, err
}

func CountPendingStudentVerifications(db *gorm.DB, channel string) (int64, error) {
	query, err := pendingVerifications(db, channel)
	if err != nil {
		return 0, err
	}
	var count int64
	err = query.Count(&count).Error
	return count, err
}

func pendingVerifications(db *gorm.DB, channel string) (*gorm.DB, error) {
	query := db.Model(&models.StudentVerificationRequest{}).Where("status = ?", models.VerificationPending)
	if channel != "" {
		if channel != "max" && channel != "telegram" {
			return nil, ErrInvalidInput
		}
		query = query.Where("channel = ?", channel)
	}
	return query, nil
}

func CancelStudentVerification(db *gorm.DB, userID, requestID uint) (*models.StudentVerificationRequest, error) {
	var request models.StudentVerificationRequest
	err := db.Transaction(func(tx *gorm.DB) error {
		if _, err := verificationUser(tx, userID); err != nil {
			return err
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND user_id = ?", requestID, userID).First(&request).Error; err != nil {
			return wrapNotFound(err)
		}
		if request.Status != models.VerificationPending {
			return ErrAlreadyExists
		}
		now := tx.NowFunc()
		request.Status, request.ProofToken, request.ReviewedAt = models.VerificationCancelled, "", &now
		if err := tx.Save(&request).Error; err != nil {
			return err
		}
		return clearVerificationPreview(tx, userID)
	})
	return &request, err
}

func ReviewStudentVerification(db *gorm.DB, requestID uint, review StudentVerificationReview) (*models.StudentVerificationRequest, error) {
	if (review.ReviewerChannel != "max" && review.ReviewerChannel != "telegram") || review.ReviewerExternalID <= 0 {
		return nil, ErrInvalidInput
	}
	review.Reason = strings.TrimSpace(review.Reason)
	if len([]rune(review.Reason)) > 300 {
		return nil, ErrInvalidInput
	}
	var request models.StudentVerificationRequest
	err := db.Transaction(func(tx *gorm.DB) error {
		if review.Authorize != nil {
			if err := review.Authorize(tx); err != nil {
				return err
			}
		}
		// Read identity without locking, then acquire user before request everywhere.
		if err := tx.Where("id = ? AND channel = ?", requestID, review.ReviewerChannel).First(&request).Error; err != nil {
			return wrapNotFound(err)
		}
		user, err := verificationUser(tx, request.UserID)
		if err != nil {
			return err
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&request, requestID).Error; err != nil {
			return wrapNotFound(err)
		}
		if request.Status != models.VerificationPending {
			return ErrAlreadyExists
		}
		if user.Platform() != request.Channel || user.MyUniversityID == nil || *user.MyUniversityID != request.UniversityID {
			return ErrNotFound
		}
		now := tx.NowFunc()
		request.ProofToken, request.ReviewedAt, request.ReviewerChannel, request.ReviewerExternalID, request.Reason = "", &now, review.ReviewerChannel, review.ReviewerExternalID, review.Reason
		request.Status = models.VerificationRejected
		if review.Approved {
			request.Status = models.VerificationApproved
			if err := tx.Model(user).Updates(map[string]any{"verified_at": now, "verified_university_id": request.UniversityID}).Error; err != nil {
				return err
			}
		}
		if err := tx.Save(&request).Error; err != nil {
			return err
		}
		return clearVerificationPreview(tx, user.ID)
	})
	return &request, err
}

func SetSearchPool(db *gorm.DB, userID uint, pool string) (*models.User, error) {
	if !models.IsValidSearchPool(pool) {
		return nil, ErrInvalidInput
	}
	err := db.Transaction(func(tx *gorm.DB) error {
		user, err := verificationUser(tx, userID)
		if err != nil {
			return err
		}
		if pool == models.SearchPoolVerified && (!user.IsStudentVerified() || (user.Platform() != "max" && user.Platform() != "telegram")) {
			return ErrVerificationRequired
		}
		return tx.Model(user).Update("search_pool", pool).Error
	})
	if err != nil {
		return nil, err
	}
	return GetUser(db, userID)
}

func clearVerificationPreview(tx *gorm.DB, userID uint) error {
	return tx.Model(&models.BotSession{}).Where("user_id = ?", userID).Updates(map[string]any{"verification_photo_token": "", "verification_university_id": nil, "verification_token": ""}).Error
}

func invalidateStudentVerification(tx *gorm.DB, userID uint) error {
	if err := tx.Model(&models.User{}).Where("id = ?", userID).Updates(map[string]any{"verified_at": nil, "verified_university_id": nil, "search_pool": models.SearchPoolAll}).Error; err != nil {
		return err
	}
	if err := tx.Model(&models.StudentVerificationRequest{}).Where("user_id = ? AND status = ?", userID, models.VerificationPending).Updates(map[string]any{"status": models.VerificationCancelled, "proof_token": "", "reviewed_at": tx.NowFunc()}).Error; err != nil {
		return err
	}
	return clearVerificationPreview(tx, userID)
}
