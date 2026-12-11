package maxbot

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"studak/internal/crud"
	"studak/internal/models"
)

type unavailableProofError struct{}

func (unavailableProofError) Error() string          { return "proof unavailable" }
func (unavailableProofError) PhotoUnavailable() bool { return true }

type verificationReviewMessenger struct {
	*verificationUIMessenger
	unavailableToken string
}

func (m *verificationReviewMessenger) SendPhotoContext(ctx context.Context, id int64, text string, rows [][]Button, photo map[string]string) error {
	if photo["token"] == m.unavailableToken {
		return unavailableProofError{}
	}
	return m.verificationUIMessenger.SendPhotoContext(ctx, id, text, rows, photo)
}

func TestModeratorCanReviewOwnVerification(t *testing.T) {
	for _, channel := range []string{"telegram", "max"} {
		t.Run(channel, func(t *testing.T) {
			t.Setenv("ADMIN_TELEGRAM_IDS", "70")
			t.Setenv("ADMIN_MAX_IDS", "70")
			q := newVerificationUI(t, channel)
			request := q.submit("staff-proof")
			q.click("admin:vqueue:0")
			if q.last().photo != nil || q.request().Status != models.VerificationPending {
				t.Fatal("an ordinary user accessed the moderation queue")
			}
			_, err := crud.ChangeStaffRole(q.db, channel, 70, channel, q.id, crud.StaffModerator)
			q.must(err)
			q.click("admin:vqueue:0")
			approve := uiPayload(q.last().rows, "admin:vapprove:")
			if approve == "" || q.last().photo["token"] != "staff-proof" {
				t.Fatal("moderator did not receive their request with the approval controls")
			}
			q.click(approve)
			confirm := uiPayload(q.last().rows, "admin:confirm:")
			if confirm == "" {
				t.Fatal("approval confirmation missing")
			}
			q.click(confirm)
			decision := q.request()
			if decision.ID != request.ID || decision.Status != models.VerificationApproved || decision.ReviewerExternalID != q.id || !q.refresh().IsStudentVerified() {
				t.Fatal("moderator approval of their request did not persist")
			}
			state := q.state()
			if state.AdminToken != "" || state.VerificationToken != "" || decision.ProofToken != "" {
				t.Fatal("approval retained the confirmation or private proof")
			}
			q.click(confirm)
			if !strings.Contains(q.last().text, "устарело") {
				t.Fatal("a used confirmation remained active")
			}
		})
	}
}

func TestVerificationQueueKeepsNavigationWhenPhotoFails(t *testing.T) {
	t.Setenv("ADMIN_TELEGRAM_IDS", "101")
	const ownerID int64 = 101
	q := newVerificationUI(t, "telegram")
	const brokenToken = "unavailable-proof"
	first, err := crud.SubmitStudentVerification(q.db, q.user.ID, "telegram", brokenToken)
	q.must(err)
	secondID := int64(102)
	second, err := crud.CreateUser(q.db, crud.CreateUserInput{Name: "Студент", Age: 20, TelegramID: &secondID, MyUniversityID: q.user.MyUniversityID})
	q.must(err)
	secondRequest, err := crud.SubmitStudentVerification(q.db, second.ID, "telegram", "readable-proof")
	q.must(err)
	q.bot.Messenger = &verificationReviewMessenger{verificationUIMessenger: q.m, unavailableToken: brokenToken}

	q.must(q.bot.onCallback(ownerID, "admin:vqueue:0"))
	failed := q.last()
	if uiButton(failed.rows, "admin:vqueue:1") == "" || uiPayload(failed.rows, "admin:vapprove:") != "" {
		t.Fatalf("unavailable photo exposed approval or hid the next request: %+v", failed)
	}
	q.must(q.bot.onCallback(ownerID, fmt.Sprintf("admin:vapprove:%d", first.ID)))
	if uiPayload(q.last().rows, "admin:confirm:") != "" {
		t.Fatal("approval confirmation offered before proof was delivered")
	}
	q.must(q.bot.onCallback(ownerID, "admin:vqueue:1"))
	available := q.last()
	if available.photo["token"] != "readable-proof" || uiButton(available.rows, fmt.Sprintf("admin:vapprove:%d", secondRequest.ID)) == "" {
		t.Fatalf("second proof not shown: %+v", available)
	}
	q.must(q.bot.onCallback(ownerID, fmt.Sprintf("admin:vapprove:%d", secondRequest.ID)))
	confirm := uiPayload(q.last().rows, "admin:confirm:")
	if confirm == "" {
		t.Fatal("approval confirmation missing")
	}
	q.must(q.bot.onCallback(ownerID, confirm))
	notice := q.m.sent[len(q.m.sent)-2]
	if notificationButton := uiButton(notice.rows, "verify:feed"); notificationButton != "Только проверенные" {
		t.Fatalf("approval notice did not link to the verified pool: %+v", notice)
	}
	stillPending, err := crud.GetStudentVerificationRequest(q.db, first.ID)
	q.must(err)
	if stillPending.Status != models.VerificationPending {
		t.Fatal("failed photo delivery changed the first request")
	}

	q.bot.Messenger = q.m
	q.must(q.bot.onCallback(ownerID, "admin:vqueue:0"))
	q.must(q.bot.onCallback(ownerID, fmt.Sprintf("admin:vreject:%d", first.ID)))
	reason := fmt.Sprintf("admin:vreason:%d:data", first.ID)
	if uiButton(q.last().rows, reason) == "" {
		t.Fatal("rejection reason missing")
	}
	q.must(q.bot.onCallback(ownerID, reason))
	confirm = uiPayload(q.last().rows, "admin:confirm:")
	if confirm == "" {
		t.Fatal("rejection confirmation missing")
	}
	q.must(q.bot.onCallback(ownerID, confirm))
	rejected, err := crud.GetStudentVerificationRequest(q.db, first.ID)
	q.must(err)
	if rejected.Status != models.VerificationRejected || rejected.ProofToken != "" {
		t.Fatal("rejecting did not remove the private proof")
	}
	notice = q.m.sent[len(q.m.sent)-2]
	if uiButton(notice.rows, "verify:home") != verificationButtonLabel || !strings.Contains(notice.text, rejected.Reason) {
		t.Fatalf("rejection notice should show the reason and allow a new submission: %+v", notice)
	}
}

func TestVerificationRejectsApprovalWhenProofChangesBeforeConfirm(t *testing.T) {
	t.Setenv("ADMIN_MAX_IDS", "101")
	const ownerID int64 = 101
	q := newVerificationUI(t, "max")
	request, err := crud.SubmitStudentVerification(q.db, q.user.ID, "max", "readable-proof")
	q.must(err)
	approve := fmt.Sprintf("admin:vapprove:%d", request.ID)
	q.must(q.bot.onCallback(ownerID, "admin:vqueue:0"))
	q.must(q.bot.onCallback(ownerID, approve))
	confirm := uiPayload(q.last().rows, "admin:confirm:")
	if confirm == "" {
		t.Fatal("approval confirmation missing")
	}
	q.must(q.db.Model(request).Update("proof_token", "https://example.invalid/unavailable-proof").Error)
	q.must(q.bot.onCallback(ownerID, confirm))
	if q.refresh().IsStudentVerified() || q.request().Status != models.VerificationPending {
		t.Fatal("invalid proof accepted from an older confirmation")
	}
	q.must(q.bot.onCallback(ownerID, approve))
	if uiPayload(q.last().rows, "admin:confirm:") != "" {
		t.Fatal("invalid proof offered a new approval confirmation")
	}
}

func TestStaffWizardGrantsAndRevokesMessengerSpecificModeration(t *testing.T) {
	t.Setenv("ADMIN_TELEGRAM_IDS", "101")
	t.Setenv("ADMIN_MAX_IDS", "")
	const ownerID, moderatorID int64 = 101, 102
	q := newVerificationUI(t, "telegram")
	maxBot := &Bot{DB: q.db, Channel: "max", Messenger: q.m}
	owner, err := q.bot.session(ownerID)
	q.must(err)
	owner.Step = stepAge
	owner.DraftName = "Черновик"
	q.must(q.bot.saveSession(owner))

	ownerClick := func(payload string) {
		t.Helper()
		q.must(q.bot.onCallback(ownerID, payload))
	}
	ownerClick("admin:staff")
	ownerClick("admin:staffadd")
	ownerClick("admin:staffplatform:max")
	q.must(q.bot.onMessage(ownerID, Body{Text: "102"}))
	ownerClick("admin:staffrole:max:102:mod")
	confirmGrant := uiPayload(q.last().rows, "admin:confirm:")
	if confirmGrant == "" {
		t.Fatal("role change confirmation missing")
	}
	q.must(maxBot.onMessage(moderatorID, Body{Text: "/admin"}))
	if !strings.Contains(q.last().text, "Нет доступа") {
		t.Fatal("unconfirmed moderator could open admin panel")
	}
	ownerClick(confirmGrant)
	q.must(maxBot.onMessage(moderatorID, Body{Text: "/admin"}))
	if uiButton(q.last().rows, "admin:vhome") == "" || uiButton(q.last().rows, "admin:staff") != "" {
		t.Fatalf("incorrect moderator permissions: %+v", q.last())
	}
	q.must(q.bot.onMessage(moderatorID, Body{Text: "/admin"}))
	if !strings.Contains(q.last().text, "Нет доступа") {
		t.Fatal("MAX grant also gave Telegram permissions")
	}
	ownerClick("admin:staffuser:max:102")
	ownerClick("admin:staffrole:max:102:off")
	confirmRevoke := uiPayload(q.last().rows, "admin:confirm:")
	if confirmRevoke == "" {
		t.Fatal("revocation confirmation missing")
	}
	ownerClick(confirmRevoke)
	q.must(maxBot.onCallback(moderatorID, "admin:vhome"))
	if !strings.Contains(q.last().text, "Нет доступа") {
		t.Fatal("revoked user kept access through an old button")
	}
	var auditCount int64
	q.must(q.db.Model(&models.StaffAudit{}).Where("target_channel = ? AND target_external_id = ?", "max", moderatorID).Count(&auditCount).Error)
	if auditCount != 2 {
		t.Fatalf("grant and revoke should both be recorded, got %d audit records", auditCount)
	}
	reloaded, err := q.bot.session(ownerID)
	q.must(err)
	if reloaded.Step != stepAge || reloaded.DraftName != "Черновик" {
		t.Fatal("staff wizard changed profile draft")
	}
}
