package crud

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"
	"studak/internal/models"
)

func verificationFixture(t *testing.T) (*gorm.DB, *models.User, *models.University) {
	t.Helper()
	now := time.Now().UTC()
	db := feedDB(t, &now)
	university := &models.University{Name: "Университет проверки", ShortName: "УП"}
	if err := db.Create(university).Error; err != nil {
		t.Fatal(err)
	}
	id := int64(1001)
	user, err := CreateUser(db, CreateUserInput{Name: "Анна", Age: 21, TelegramID: &id, MyUniversityID: &university.ID})
	if err != nil {
		t.Fatal(err)
	}
	return db, user, university
}

func TestStudentVerificationReviewAndPool(t *testing.T) {
	db, user, uni := verificationFixture(t)
	if _, err := SetSearchPool(db, user.ID, models.SearchPoolVerified); !errors.Is(err, ErrVerificationRequired) {
		t.Fatalf("unverified pool allowed: %v", err)
	}
	request, err := SubmitStudentVerification(db, user.ID, "telegram", "private-proof", uni.ID)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := CountPendingStudentVerifications(db, ""); err != nil || n != 1 {
		t.Fatalf("pending=%d err=%v", n, err)
	}
	if _, err := SubmitStudentVerification(db, user.ID, "telegram", "other-proof", uni.ID); !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("duplicate pending allowed: %v", err)
	}
	raw, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "private-proof") || strings.Contains(string(raw), "proof_token") {
		t.Fatal("proof leaks in JSON")
	}
	if _, err := ReviewStudentVerification(db, request.ID, StudentVerificationReview{ReviewerChannel: "max", ReviewerExternalID: 2000, Approved: true}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign media review allowed: %v", err)
	}
	denied := errors.New("staff access revoked")
	if _, err := ReviewStudentVerification(db, request.ID, StudentVerificationReview{ReviewerChannel: "telegram", ReviewerExternalID: *user.TelegramID, Approved: true, Authorize: func(*gorm.DB) error { return denied }}); !errors.Is(err, denied) {
		t.Fatalf("review ignored role check: %v", err)
	}
	approved, err := ReviewStudentVerification(db, request.ID, StudentVerificationReview{ReviewerChannel: "telegram", ReviewerExternalID: *user.TelegramID, Approved: true})
	if err != nil {
		t.Fatal(err)
	}
	if approved.Status != models.VerificationApproved || approved.ProofToken != "" || approved.ReviewedAt == nil {
		t.Fatalf("approval retained proof or lost result: %+v", approved)
	}
	if n, err := CountPendingStudentVerifications(db, ""); err != nil || n != 0 {
		t.Fatalf("decision did not update queue: %d %v", n, err)
	}
	user, err = GetUser(db, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !user.IsStudentVerified() || user.SearchPool != models.SearchPoolAll {
		t.Fatal("approval failed or changed pool without consent")
	}
	raw, err = json.Marshal(user)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"is_student_verified":true`) || strings.Contains(string(raw), "verified_at") || strings.Contains(string(raw), "verified_university_id") {
		t.Fatalf("unsafe user JSON: %s", raw)
	}
	user, err = SetSearchPool(db, user.ID, models.SearchPoolVerified)
	if err != nil || user.SearchPool != models.SearchPoolVerified {
		t.Fatalf("verified user cannot choose pool: %v", err)
	}
	if _, err := ReviewStudentVerification(db, request.ID, StudentVerificationReview{ReviewerChannel: "telegram", ReviewerExternalID: 2001, Approved: false, Reason: "Позднее решение"}); !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("second reviewer rewrote decision: %v", err)
	}
	current, err := FindCurrentStudentVerification(db, user.ID)
	if err != nil || current.Status != models.VerificationApproved {
		t.Fatalf("decision was replaced: %+v %v", current, err)
	}
}

func TestStudentVerificationCancelRejectAndReplacement(t *testing.T) {
	db, user, uni := verificationFixture(t)
	first, err := SubmitStudentVerification(db, user.ID, "telegram", "proof-a", uni.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := CancelStudentVerification(db, user.ID+1, first.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign cancellation allowed: %v", err)
	}
	cancelled, err := CancelStudentVerification(db, user.ID, first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cancelled.Status != models.VerificationCancelled || cancelled.ProofToken != "" {
		t.Fatal("cancel retained proof")
	}
	second, err := SubmitStudentVerification(db, user.ID, "telegram", "proof-b", uni.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := CancelStudentVerification(db, user.ID, first.ID); !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("old cancellation accepted: %v", err)
	}
	if _, err := ReviewStudentVerification(db, first.ID, StudentVerificationReview{ReviewerChannel: "telegram", ReviewerExternalID: 2000, Approved: true}); !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("old approval accepted: %v", err)
	}
	active, err := GetStudentVerificationRequest(db, second.ID)
	if err != nil || active.Status != models.VerificationPending || active.ProofToken != "proof-b" {
		t.Fatal("old action touched replacement")
	}
	rejected, err := ReviewStudentVerification(db, second.ID, StudentVerificationReview{ReviewerChannel: "telegram", ReviewerExternalID: 2000, Reason: "Не видно актуального обучения"})
	if err != nil {
		t.Fatal(err)
	}
	if rejected.Status != models.VerificationRejected || rejected.Reason == "" || rejected.ProofToken != "" {
		t.Fatal("rejection did not preserve reason or removed proof incorrectly")
	}
	user, err = GetUser(db, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if user.IsStudentVerified() || user.SearchPool != models.SearchPoolAll {
		t.Fatal("rejection granted verification or disabled general pool")
	}
	if _, err := SubmitStudentVerification(db, user.ID, "telegram", "proof-c", uni.ID); err != nil {
		t.Fatalf("cannot resubmit after rejection: %v", err)
	}
}

func TestStudentVerificationUniversityEditAndDeletion(t *testing.T) {
	for _, approve := range []bool{false, true} {
		t.Run(map[bool]string{false: "pending", true: "approved"}[approve], func(t *testing.T) {
			db, user, uni := verificationFixture(t)
			request, err := SubmitStudentVerification(db, user.ID, "telegram", "private-proof", uni.ID)
			if err != nil {
				t.Fatal(err)
			}
			if approve {
				if _, err := ReviewStudentVerification(db, request.ID, StudentVerificationReview{ReviewerChannel: "telegram", ReviewerExternalID: 2000, Approved: true}); err != nil {
					t.Fatal(err)
				}
				if _, err := SetSearchPool(db, user.ID, models.SearchPoolVerified); err != nil {
					t.Fatal(err)
				}
			}
			other := models.University{Name: "Другой университет"}
			if err := db.Create(&other).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Create(&models.BotSession{Channel: "telegram", ExternalID: *user.TelegramID, UserID: &user.ID, Step: "menu", VerificationPhotoToken: "draft-proof", VerificationUniversityID: &uni.ID, VerificationToken: "old-token"}).Error; err != nil {
				t.Fatal(err)
			}
			updated, err := UpdateUser(db, user.ID, UpdateUserInput{MyUniversityID: &other.ID})
			if err != nil {
				t.Fatal(err)
			}
			if updated.IsStudentVerified() || updated.VerifiedAt != nil || updated.SearchPool != models.SearchPoolAll {
				t.Fatal("university change retained approval/pool")
			}
			stored, err := GetStudentVerificationRequest(db, request.ID)
			if err != nil {
				t.Fatal(err)
			}
			if stored.ProofToken != "" || (!approve && stored.Status != models.VerificationCancelled) {
				t.Fatal("pending proof survived university edit")
			}
			var session models.BotSession
			if err := db.Where("user_id = ?", user.ID).First(&session).Error; err != nil {
				t.Fatal(err)
			}
			if session.VerificationPhotoToken != "" || session.VerificationUniversityID != nil || session.VerificationToken != "" {
				t.Fatal("preview survived university edit")
			}
			if _, err := SubmitStudentVerification(db, user.ID, "telegram", "old-university-proof", uni.ID); !errors.Is(err, ErrNotFound) {
				t.Fatalf("old preview submitted for new university: %v", err)
			}
			if _, err := SubmitStudentVerification(db, user.ID, "telegram", "new-proof", other.ID); err != nil {
				t.Fatal(err)
			}
			if err := db.Model(&session).Update("step", "delete:confirmation").Error; err != nil {
				t.Fatal(err)
			}
			if err := DeleteMessengerProfile(db, user.ID, *user.TelegramID, "telegram", "delete:confirmation"); err != nil {
				t.Fatal(err)
			}
			var count int64
			if err := db.Model(&models.StudentVerificationRequest{}).Where("user_id = ?", user.ID).Count(&count).Error; err != nil || count != 0 {
				t.Fatalf("deleted profile retained proofs: %d %v", count, err)
			}
		})
	}
}

func TestStudentVerificationBanClearsPendingAndPreview(t *testing.T) {
	db, user, uni := verificationFixture(t)
	request, err := SubmitStudentVerification(db, user.ID, "telegram", "private-proof", uni.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := SetUserBanned(db, user.ID, true); err != nil {
		t.Fatal(err)
	}
	stored, err := GetStudentVerificationRequest(db, request.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Status != models.VerificationCancelled || stored.ProofToken != "" {
		t.Fatal("banned request stuck in queue")
	}
	if count, err := CountPendingStudentVerifications(db, ""); err != nil || count != 0 {
		t.Fatalf("ban counter mismatch: %d %v", count, err)
	}
}

func TestVerifiedPoolSymmetricPolicyCoversFeedInboxAndOldActions(t *testing.T) {
	for _, c := range []struct {
		name                                                                    string
		viewerVerified, peerVerified, viewerRestricted, peerRestricted, allowed bool
	}{
		{"general includes unverified", false, false, false, false, true},
		{"general includes verified", false, true, false, false, true},
		{"unverified cannot enter restricted peer", false, true, false, true, false},
		{"restricted cannot see unverified", true, false, true, false, false},
		{"verified general reaches restricted", true, true, false, true, true},
		{"restricted reaches verified general", true, true, true, false, true},
		{"restricted pair", true, true, true, true, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			db, viewer, uni := verificationFixture(t)
			peerID := int64(1002)
			peer, err := CreateUser(db, CreateUserInput{Name: "Борис", Age: 22, TelegramID: &peerID, MyUniversityID: &uni.ID})
			if err != nil {
				t.Fatal(err)
			}
			for i, u := range []*models.User{viewer, peer} {
				verified, restricted := c.viewerVerified, c.viewerRestricted
				if i == 1 {
					verified, restricted = c.peerVerified, c.peerRestricted
				}
				if verified {
					if err := db.Model(u).Updates(map[string]any{"verified_at": db.NowFunc(), "verified_university_id": uni.ID}).Error; err != nil {
						t.Fatal(err)
					}
				}
				if restricted {
					if _, err := SetSearchPool(db, u.ID, models.SearchPoolVerified); err != nil {
						t.Fatal(err)
					}
				}
			}
			got, err := GetNextProfile(db, viewer.ID)
			if c.allowed {
				if err != nil || got.ID != peer.ID {
					t.Fatalf("valid feed excluded: %+v %v", got, err)
				}
			} else if !errors.Is(err, ErrNoProfiles) {
				t.Fatalf("restricted feed leaked: %+v %v", got, err)
			}
			// A historic incoming like must still obey the present pair policy.
			if err := db.Create(&models.Like{FromUserID: peer.ID, ToUserID: viewer.ID, IsLike: true}).Error; err != nil {
				t.Fatal(err)
			}
			got, err = NextIncomingLike(db, viewer.ID)
			if c.allowed {
				if err != nil || got.ID != peer.ID {
					t.Fatalf("valid inbox excluded: %+v %v", got, err)
				}
			} else if !errors.Is(err, ErrNoProfiles) {
				t.Fatalf("restricted inbox leaked: %+v %v", got, err)
			}
			for _, react := range []func() (*LikeResult, error){
				func() (*LikeResult, error) { return ReactOnce(db, viewer.ID, peer.ID, true, true) },
				func() (*LikeResult, error) { return SetLike(db, viewer.ID, peer.ID, true) },
			} {
				_, err := react()
				if c.allowed {
					if err != nil && !errors.Is(err, ErrAlreadyExists) {
						t.Fatalf("valid action rejected: %v", err)
					}
				} else if !errors.Is(err, ErrNotFound) {
					t.Fatalf("old action/REST bypassed pool: %v", err)
				}
			}
		})
	}
}

func TestPendingContactCannotBypassChangedVerificationPool(t *testing.T) {
	db, viewer, uni := verificationFixture(t)
	peerID := int64(1002)
	peer, err := CreateUser(db, CreateUserInput{Name: "Борис", Age: 22, TelegramID: &peerID, MyUniversityID: &uni.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := SetLike(db, viewer.ID, peer.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := SetLike(db, peer.ID, viewer.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := db.Model(peer).Updates(map[string]any{"verified_at": db.NowFunc(), "verified_university_id": uni.ID}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := SetSearchPool(db, peer.ID, models.SearchPoolVerified); err != nil {
		t.Fatal(err)
	}
	called := false
	if err := DeliverPendingMatch(db, viewer.ID, peer.ID, func(*models.User, *models.User) error { called = true; return nil }); err != nil {
		t.Fatal(err)
	}
	if called {
		t.Fatal("queued contact leaked across changed pool")
	}
	var count int64
	if err := db.Model(&models.Like{}).Where("is_mutual = ?", true).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("ineligible job left retrying: %d %v", count, err)
	}
}

func TestUniversityEditPreservesPendingGeneralPoolMatch(t *testing.T) {
	db, viewer, uni := verificationFixture(t)
	peerID := int64(1002)
	peer, err := CreateUser(db, CreateUserInput{Name: "Борис", Age: 22, TelegramID: &peerID, MyUniversityID: &uni.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := SetLike(db, viewer.ID, peer.ID, true); err != nil {
		t.Fatal(err)
	}
	if result, err := SetLike(db, peer.ID, viewer.ID, true); err != nil || !result.IsMatch {
		t.Fatalf("expected a match: %+v %v", result, err)
	}
	other := models.University{Name: "Другой университет"}
	if err := db.Create(&other).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := UpdateUser(db, viewer.ID, UpdateUserInput{MyUniversityID: &other.ID}); err != nil {
		t.Fatal(err)
	}
	deliveryCount := 0
	if err := DeliverPendingMatch(db, viewer.ID, peer.ID, func(*models.User, *models.User) error {
		deliveryCount++
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if deliveryCount != 2 {
		t.Fatalf("expected notification for both participants, got %d", deliveryCount)
	}
}
