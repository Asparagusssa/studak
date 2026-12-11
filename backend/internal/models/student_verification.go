package models

import (
	"encoding/json"
	"time"
)

const (
	SearchPoolAll         = "all"
	SearchPoolVerified    = "verified"
	VerificationPending   = "pending"
	VerificationApproved  = "approved"
	VerificationRejected  = "rejected"
	VerificationCancelled = "cancelled"
)

func IsValidSearchPool(pool string) bool { return pool == SearchPoolAll || pool == SearchPoolVerified }

// Approval applies only to the institution reviewed by staff, never to a later edit.
func (u *User) IsStudentVerified() bool {
	return u != nil && u.VerifiedAt != nil && u.VerifiedUniversityID != nil &&
		u.MyUniversityID != nil && *u.VerifiedUniversityID == *u.MyUniversityID
}

func (u User) MarshalJSON() ([]byte, error) {
	type publicUser User
	return json.Marshal(struct {
		publicUser
		StudentVerified bool `json:"is_student_verified"`
	}{publicUser: publicUser(u), StudentVerified: u.IsStudentVerified()})
}

// StudentVerificationRequest keeps the review outcome after its private proof is removed.
type StudentVerificationRequest struct {
	ID                 uint       `gorm:"primaryKey" json:"id"`
	UserID             uint       `gorm:"not null;index;uniqueIndex:idx_verification_one_pending,where:status = 'pending'" json:"-"`
	User               *User      `gorm:"constraint:OnDelete:CASCADE" json:"-"`
	UniversityID       uint       `gorm:"not null" json:"-"`
	Channel            string     `gorm:"size:16;not null;check:chk_verification_channel,channel IN ('max','telegram')" json:"-"`
	ProofToken         string     `gorm:"type:text;not null;default:''" json:"-"`
	Status             string     `gorm:"size:16;not null;default:pending;index:idx_verification_queue,priority:1;check:chk_verification_status,status IN ('pending','approved','rejected','cancelled')" json:"status"`
	Reason             string     `gorm:"size:300;not null;default:''" json:"-"`
	ReviewerChannel    string     `gorm:"size:16;not null;default:''" json:"-"`
	ReviewerExternalID int64      `gorm:"not null;default:0" json:"-"`
	ReviewedAt         *time.Time `json:"-"`
	CreatedAt          time.Time  `gorm:"index:idx_verification_queue,priority:2" json:"created_at"`
	UpdatedAt          time.Time  `json:"-"`
}
