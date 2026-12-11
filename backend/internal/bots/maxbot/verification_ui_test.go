package maxbot

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"gorm.io/gorm"
	"studak/internal/crud"
	"studak/internal/models"
)

type verificationUIDelivery struct {
	text  string
	rows  [][]Button
	photo map[string]string
}
type verificationUIMessenger struct{ sent []verificationUIDelivery }

func (m *verificationUIMessenger) SendContext(_ context.Context, _ int64, text string, rows [][]Button) error {
	m.sent = append(m.sent, verificationUIDelivery{text: text, rows: rows})
	return nil
}
func (m *verificationUIMessenger) SendPhotoContext(_ context.Context, _ int64, text string, rows [][]Button, photo map[string]string) error {
	m.sent = append(m.sent, verificationUIDelivery{text: text, rows: rows, photo: photo})
	return nil
}
func (m *verificationUIMessenger) AnswerCallbackContext(context.Context, string, string) error {
	return nil
}

type verificationUI struct {
	t    *testing.T
	db   *gorm.DB
	bot  *Bot
	m    *verificationUIMessenger
	id   int64
	user *models.User
}

func newVerificationUI(t *testing.T, channel string) *verificationUI {
	t.Helper()
	db, err := testDB(filepath.Join(t.TempDir(), "verify-ui.db"))
	if err != nil {
		t.Fatal(err)
	}
	pool, _ := db.DB()
	t.Cleanup(func() { _ = pool.Close() })
	u := models.University{Name: "Тестовый университет", ShortName: "ТУ"}
	if err := db.Create(&u).Error; err != nil {
		t.Fatal(err)
	}
	id := int64(71)
	in := crud.CreateUserInput{Name: "Анна", Age: 21, Gender: "female", MyUniversityID: &u.ID}
	if channel == "telegram" {
		in.TelegramID, in.TelegramPhotoID = &id, "avatar-token"
	} else {
		in.MaxID, in.MaxPhotoToken, in.MaxContact = &id, "avatar-token", "https://max.ru/u/annaTest"
	}
	user, err := crud.CreateUser(db, in)
	if err != nil {
		t.Fatal(err)
	}
	m := &verificationUIMessenger{}
	return &verificationUI{t: t, db: db, m: m, id: id, user: user, bot: &Bot{DB: db, Channel: channel, Messenger: m}}
}
func (q *verificationUI) must(err error) {
	q.t.Helper()
	if err != nil {
		q.t.Fatal(err)
	}
}
func (q *verificationUI) click(payload string) { q.t.Helper(); q.must(q.bot.onCallback(q.id, payload)) }
func (q *verificationUI) photo(token string) {
	q.t.Helper()
	raw, _ := json.Marshal(map[string]string{"token": token})
	q.must(q.bot.onMessage(q.id, Body{Attachments: []Attachment{{Type: "image", Payload: raw}}}))
}
func (q *verificationUI) last() verificationUIDelivery {
	q.t.Helper()
	if len(q.m.sent) == 0 {
		q.t.Fatal("no UI message")
	}
	return q.m.sent[len(q.m.sent)-1]
}
func (q *verificationUI) state() models.BotSession {
	q.t.Helper()
	s, err := q.bot.session(q.id)
	q.must(err)
	return *s
}
func (q *verificationUI) refresh() *models.User {
	q.t.Helper()
	u, err := crud.GetUser(q.db, q.user.ID)
	q.must(err)
	return u
}
func (q *verificationUI) request() *models.StudentVerificationRequest {
	q.t.Helper()
	r, err := crud.FindCurrentStudentVerification(q.db, q.user.ID)
	q.must(err)
	return r
}
func uiPayload(rows [][]Button, prefix string) string {
	for _, row := range rows {
		for _, b := range row {
			if strings.HasPrefix(b.Payload, prefix) {
				return b.Payload
			}
		}
	}
	return ""
}
func uiButton(rows [][]Button, payload string) string {
	for _, row := range rows {
		for _, b := range row {
			if b.Payload == payload {
				return b.Text
			}
		}
	}
	return ""
}
func (q *verificationUI) submit(token string) *models.StudentVerificationRequest {
	q.t.Helper()
	q.click("verify:begin")
	q.photo(token)
	submit := uiPayload(q.last().rows, "verify:submit:")
	if submit == "" {
		q.t.Fatal("no preview confirmation")
	}
	q.click(submit)
	return q.request()
}

func TestVerificationPreviewIsSeparateAndStaleButtonsCannotSubmit(t *testing.T) {
	for _, channel := range []string{"max", "telegram"} {
		t.Run(channel, func(t *testing.T) {
			q := newVerificationUI(t, channel)
			q.must(q.bot.onStart(q.id, ""))
			rows := q.last().rows
			if len(rows) < 5 || len(rows[1]) != 2 || rows[1][0].Payload != "menu:incoming" || rows[1][1].Payload != "menu:profile" {
				t.Fatalf("likes and profile must share a row: %+v", rows)
			}
			if len(rows[2]) != 1 || rows[2][0].Text != verificationButtonLabel || rows[2][0].Payload != "verify:home" {
				t.Fatalf("verification must be on the next full-width row: %+v", rows)
			}
			if rows[len(rows)-1][0].Payload != "privacy:home" {
				t.Fatal("settings no longer at bottom")
			}
			q.click("verify:only")
			if q.refresh().SearchPool != models.SearchPoolAll {
				t.Fatal("unapproved user enabled verified feed")
			}
			q.click("verify:begin")
			if !strings.Contains(q.last().text, "закрой ФИО") || !strings.Contains(q.last().text, "не появится в анкете") {
				t.Fatal("proof instructions must explain redaction and privacy")
			}
			q.photo("first-private-proof")
			oldSubmit := uiPayload(q.last().rows, "verify:submit:")
			if q.last().photo["token"] != "first-private-proof" || oldSubmit == "" {
				t.Fatal("proof preview not displayed")
			}
			var count int64
			q.must(q.db.Model(&models.StudentVerificationRequest{}).Count(&count).Error)
			if count != 0 {
				t.Fatal("preview submitted without confirmation")
			}
			user := q.refresh()
			if user.MaxPhotoToken != "avatar-token" && user.TelegramPhotoID != "avatar-token" {
				t.Fatal("proof replaced profile photo")
			}
			q.photo("replacement-private-proof")
			if oldSubmit == uiPayload(q.last().rows, "verify:submit:") {
				t.Fatal("replacement reused confirmation")
			}
			q.click(oldSubmit)
			q.must(q.db.Model(&models.StudentVerificationRequest{}).Count(&count).Error)
			if count != 0 || q.state().VerificationPhotoToken != "" {
				t.Fatal("old confirmation submitted a replacement or retained abandoned proof")
			}
			q.click("verify:begin")
			q.photo("cancelled-preview")
			q.must(q.bot.onMessage(q.id, Body{Text: "/menu"}))
			if q.state().VerificationPhotoToken != "" || q.state().Step != stepMenu {
				t.Fatal("menu did not clear private preview")
			}
			q.click("menu:profile")
			if q.last().photo["token"] != "avatar-token" {
				t.Fatal("profile now shows private proof")
			}
		})
	}
}

func TestVerificationPendingCancellationResubmissionAndApprovalUI(t *testing.T) {
	for _, channel := range []string{"max", "telegram"} {
		t.Run(channel, func(t *testing.T) {
			q := newVerificationUI(t, channel)
			first := q.submit("private-proof-one")
			if first.Status != models.VerificationPending || uiPayload(q.last().rows, "verify:cancel:") == "" {
				t.Fatal("pending state not presented")
			}
			q.click("verify:begin")
			if q.state().Step != stepMenu || !strings.Contains(q.last().text, "рассмотрении") {
				t.Fatal("pending request allowed duplicate draft")
			}
			q.click("verify:cancel:" + strconv.FormatUint(uint64(first.ID), 10))
			if r := q.request(); r.Status != models.VerificationCancelled || r.ProofToken != "" {
				t.Fatal("cancellation retained pending proof")
			}
			second := q.submit("private-proof-two")
			q.click("verify:cancel:" + strconv.FormatUint(uint64(first.ID), 10))
			if q.request().Status != models.VerificationPending {
				t.Fatal("old cancel button cancelled replacement request")
			}
			_, err := crud.ReviewStudentVerification(q.db, second.ID, crud.StudentVerificationReview{ReviewerChannel: channel, ReviewerExternalID: 999, Reason: "Не видно учебного заведения"})
			q.must(err)
			q.click("verify:home")
			if !strings.Contains(q.last().text, "Не видно учебного заведения") || uiPayload(q.last().rows, "verify:begin") == "" {
				t.Fatal("rejection does not explain how to retry")
			}
			third := q.submit("private-proof-three")
			_, err = crud.ReviewStudentVerification(q.db, third.ID, crud.StudentVerificationReview{ReviewerChannel: channel, ReviewerExternalID: 999, Approved: true})
			q.must(err)
			q.must(q.bot.onStart(q.id, ""))
			if uiPayload(q.last().rows, "verify:home") != "" || uiButton(q.last().rows, "verify:feed") != "Только проверенные" {
				t.Fatal("approved main menu did not replace verification entry")
			}
			if q.refresh().SearchPool != models.SearchPoolAll {
				t.Fatal("approval silently enabled restrictive filter")
			}
			q.click("verify:feed")
			q.click("verify:only")
			if q.refresh().SearchPool != models.SearchPoolVerified || uiButton(q.last().rows, "verify:all") != "Все анкеты" {
				t.Fatal("verified filter has no way back to all")
			}
			q.click("verify:all")
			if q.refresh().SearchPool != models.SearchPoolAll {
				t.Fatal("could not restore all feed")
			}
			if !strings.Contains(formatProfile(q.refresh()), "✅ Учёба подтверждена") {
				t.Fatal("approved profile missing badge")
			}
			other := models.University{Name: "Другое учебное заведение", ShortName: "ДУЗ"}
			q.must(q.db.Create(&other).Error)
			_, err = crud.UpdateUser(q.db, q.user.ID, crud.UpdateUserInput{MyUniversityID: &other.ID})
			q.must(err)
			q.click("verify:only")
			if q.refresh().IsStudentVerified() || q.refresh().SearchPool != models.SearchPoolAll {
				t.Fatal("institution change kept approval or filter")
			}
			q.must(q.bot.onStart(q.id, ""))
			if uiButton(q.last().rows, "verify:home") != verificationButtonLabel {
				t.Fatal("revoked approval left stale main entry")
			}
		})
	}
}

func TestVerificationPreviewBoundToCurrentUniversity(t *testing.T) {
	q := newVerificationUI(t, "max")
	q.click("verify:begin")
	q.photo("old-university-proof")
	submit := uiPayload(q.last().rows, "verify:submit:")
	other := models.University{Name: "Новый университет", ShortName: "НУ"}
	q.must(q.db.Create(&other).Error)
	_, err := crud.UpdateUser(q.db, q.user.ID, crud.UpdateUserInput{MyUniversityID: &other.ID})
	q.must(err)
	q.click(submit)
	var count int64
	q.must(q.db.Model(&models.StudentVerificationRequest{}).Count(&count).Error)
	if count != 0 || q.state().VerificationPhotoToken != "" {
		t.Fatal("old proof submitted after institution changed")
	}
}

func TestVerificationRejectsAlbumsAndAbandonsPrivateDraftOnNavigation(t *testing.T) {
	q := newVerificationUI(t, "max")
	q.click("verify:begin")
	raw := json.RawMessage(`{"token":"not-an-album-proof"}`)
	q.must(q.bot.onMessage(q.id, Body{Attachments: []Attachment{{Type: "image", Payload: raw}, {Type: "image", Payload: raw}}}))
	if q.state().Step != stepVerificationPhoto || q.state().VerificationPhotoToken != "" {
		t.Fatal("album was accepted as proof")
	}
	q.photo("abandoned-private-proof")
	submit := uiPayload(q.last().rows, "verify:submit:")
	q.click("privacy:home")
	if q.state().VerificationPhotoToken != "" || q.state().VerificationToken != "" {
		t.Fatal("navigation retained an abandoned private draft")
	}
	q.click(submit)
	var count int64
	q.must(q.db.Model(&models.StudentVerificationRequest{}).Count(&count).Error)
	if count != 0 {
		t.Fatal("navigation left old submit active")
	}
}

func TestVerificationBeforeRegistrationPreservesRegistrationStep(t *testing.T) {
	q := newVerificationUI(t, "max")
	newID := int64(72)
	q.must(q.bot.onStart(newID, ""))
	q.must(q.bot.onMessage(newID, Body{Text: "Борис"}))
	q.must(q.bot.onCallback(newID, "verify:home"))
	s, err := q.bot.session(newID)
	q.must(err)
	if s.Step != stepAge || s.DraftName != "Борис" || !strings.Contains(q.last().text, "после создания анкеты") {
		t.Fatal("verification entry interrupted unfinished registration")
	}
}
