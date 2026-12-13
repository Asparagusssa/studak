package telegrambot

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"studak/internal/crud"
	"studak/internal/models"
	"testing"
)

func newScreenQA(t *testing.T) (*tgQA, *screenAPI) {
	t.Helper()
	q := newTGQA(t)
	api := &screenAPI{messages: map[int64]visibleMessage{}}
	server := httptest.NewServer(http.HandlerFunc(api.serve))
	t.Cleanup(server.Close)
	q.bot.Client.BaseURL, q.bot.Client.HTTP = server.URL, server.Client()
	return q, api
}
func (q *tgQA) pendingCard(id int64) (int64, models.BotSession) {
	q.t.Helper()
	s := q.state(id)
	var m struct{ Body struct{ Mid string } }
	q.must(json.Unmarshal([]byte(s.FeedMessage), &m))
	var chat, mid int64
	_, err := fmt.Sscanf(m.Body.Mid, "tg:%d:%d", &chat, &mid)
	q.must(err)
	return mid, s
}
func hasCallback(rows [][]button, payload string) bool {
	for _, row := range rows {
		for _, b := range row {
			if b.Data == payload {
				return true
			}
		}
	}
	return false
}

func TestResumeUndoAndMutualityStayInChat(t *testing.T) {
	q, api := newScreenQA(t)
	q.register(1001, "Анна", "female")
	q.register(1002, "Борис", "male")
	q.register(1003, "Вадим", "male")
	q.click(1001, "menu:feed")
	first, s := q.pendingCard(1001)
	peer := *s.FeedPeerID
	q.cardClick(api, 1001, first, fmt.Sprintf("skip:%d", peer))
	second, skipped := q.pendingCard(1001)
	if skipped.UndoToken == "" || skipped.UndoReactionID == nil || *skipped.FeedPeerID == peer {
		t.Fatal("last skip or next card not saved")
	}
	q.message(1001, "/menu", nil)
	menuID, _ := strconv.ParseInt(q.screenRef(1001).ID, 10, 64)
	if !hasCallback(api.snapshot()[menuID].rows, "menu:feed") {
		t.Fatal("continue action missing")
	}
	q.click(1001, "menu:feed")
	resumed, current := q.pendingCard(1001)
	if *current.FeedPeerID != *skipped.FeedPeerID || resumed == second {
		t.Fatal("resume selected another person")
	}
	if hasCallback(api.snapshot()[second].rows, fmt.Sprintf("like:%d", *skipped.FeedPeerID)) {
		t.Fatal("old unassessed copy still offers another vote")
	}
	// Undo affects only the last skip, keeps its historical card, and returns that person.
	q.click(1001, "undo:"+skipped.UndoToken)
	restored, after := q.pendingCard(1001)
	if after.FeedPeerID == nil || *after.FeedPeerID != peer || after.UndoToken != "" || restored == first {
		t.Fatal("undo did not restore the skipped candidate")
	}
	if !strings.Contains(api.snapshot()[first].text, "Пропуск отменён") || api.snapshot()[first].photo == "" {
		t.Fatal("undo erased the old card or left a false skip annotation")
	}
	var n int64
	q.must(q.db.Model(&models.Like{}).Where("from_user_id = ? AND to_user_id = ?", q.user(1001).ID, peer).Count(&n).Error)
	if n != 0 {
		t.Fatal("undo retained the skip")
	}
	q.click(1001, "undo:"+skipped.UndoToken)
	if q.state(1001).FeedPeerID == nil || *q.state(1001).FeedPeerID != peer {
		t.Fatal("stale undo changed current card")
	}
	q.cardClick(api, 1001, restored, fmt.Sprintf("like:%d", peer))
	if q.state(1001).UndoToken != "" {
		t.Fatal("like did not invalidate undo")
	}
	var target models.User
	q.must(q.db.First(&target, peer).Error)
	q.click(*target.TelegramID, fmt.Sprintf("like_back:%d", q.user(1001).ID))
	matchID := int64(0)
	for id, m := range api.snapshot() {
		if m.chat == 1001 && strings.Contains(m.text, "Симпатия взаимна") {
			matchID = id
			if !hasCallback(m.rows, "menu:feed") {
				t.Fatal("mutuality lacks continue browsing")
			}
		}
	}
	if matchID == 0 {
		t.Fatal("missing mutuality message")
	}
	q.click(1001, "menu:feed")
	if api.snapshot()[matchID].text == "" {
		t.Fatal("continue browsing consumed mutuality message")
	}
}

func TestUndoBecomesInvalidAfterAnotherReaction(t *testing.T) {
	q, api := newScreenQA(t)
	q.register(1011, "Анна", "female")
	q.register(1012, "Борис", "male")
	q.register(1013, "Вадим", "male")
	q.click(1011, "menu:feed")
	card, s := q.pendingCard(1011)
	first := *s.FeedPeerID
	q.cardClick(api, 1011, card, fmt.Sprintf("skip:%d", first))
	previous := q.state(1011).UndoToken
	card, s = q.pendingCard(1011)
	q.cardClick(api, 1011, card, fmt.Sprintf("skip:%d", *s.FeedPeerID))
	if q.state(1011).UndoToken == previous {
		t.Fatal("undo token was not rotated")
	}
	q.click(1011, "undo:"+previous)
	var n int64
	q.must(q.db.Model(&models.Like{}).Where("from_user_id = ? AND is_like = ?", q.user(1011).ID, false).Count(&n).Error)
	if n != 2 {
		t.Fatal("old undo deleted a previous skip")
	}
}

func TestReportsRequireConfirmationAndAdministratorAccess(t *testing.T) {
	t.Setenv("ADMIN_TELEGRAM_IDS", "1099")
	q := newTGQA(t)
	q.register(1021, "Анна", "female")
	q.register(1022, "Борис", "male")
	me, peer := q.user(1021), q.user(1022)
	q.click(1021, fmt.Sprintf("report:%d", peer.ID))
	s := q.state(1021)
	q.click(1021, "report_reason:"+s.ReportToken+":other")
	q.message(1021, "Просит перевести деньги", nil)
	var n int64
	q.must(q.db.Model(&models.Report{}).Count(&n).Error)
	if n != 0 {
		t.Fatal("report was submitted without confirmation")
	}
	q.click(1021, "report_submit:"+s.ReportToken)
	q.must(q.db.Model(&models.Report{}).Count(&n).Error)
	if n != 1 {
		t.Fatal("report missing")
	}
	blocked, err := crud.IsPairBlocked(q.db, me.ID, peer.ID)
	q.must(err)
	if !blocked {
		t.Fatal("reported person was not hidden")
	}
	var report models.Report
	q.must(q.db.First(&report).Error)
	q.click(1022, fmt.Sprintf("admin:report_close:%d", report.ID))
	q.must(q.db.First(&report, report.ID).Error)
	if report.Status != "open" {
		t.Fatal("ordinary user closed complaint")
	}
	q.click(1099, "admin:reports:0")
	if !hasCallback(q.last(1099).Buttons, fmt.Sprintf("admin:report:%d", report.ID)) {
		t.Fatal("admin cannot find complaint")
	}
	q.click(1099, fmt.Sprintf("admin:report:%d", report.ID))
	if !strings.Contains(q.last(1099).Text, "Просит перевести деньги") {
		t.Fatal("admin did not see report reason")
	}
	q.click(1099, fmt.Sprintf("admin:report_close:%d", report.ID))
	q.must(q.db.First(&report, report.ID).Error)
	if report.Status != "closed" {
		t.Fatal("admin close failed")
	}
	// Stale submit cannot create another report.
	q.click(1021, "report_submit:"+s.ReportToken)
	q.must(q.db.Model(&models.Report{}).Count(&n).Error)
	if n != 1 {
		t.Fatal("report replay duplicated complaint")
	}
}

func TestEachNewLikeImmediatelySendsUpdatedIncomingCount(t *testing.T) {
	q := newTGQA(t)
	q.register(1031, "Анна", "female")
	q.register(1032, "Борис", "male")
	q.register(1033, "Вадим", "male")
	q.register(1034, "Глеб", "male")
	target := q.user(1031)
	q.click(1032, fmt.Sprintf("like:%d", target.ID))
	if !strings.Contains(q.last(1031).Text, "У тебя 1 лайк") {
		t.Fatal("first like was delayed or miscounted")
	}
	q.click(1033, fmt.Sprintf("like:%d", target.ID))
	if !strings.Contains(q.last(1031).Text, "У тебя 2 лайка") {
		t.Fatal("second like was merged or miscounted")
	}
	if q.count(1031, "У тебя 1 лайк") != 1 || q.count(1031, "У тебя 2 лайка") != 1 {
		t.Fatal("per-like messages were edited or duplicated")
	}
	q.click(1031, fmt.Sprintf("skip_in:%d", q.user(1032).ID))
	q.click(1034, fmt.Sprintf("like:%d", target.ID))
	if !strings.Contains(q.last(1031).Text, "У тебя 2 лайка") {
		t.Fatal("answered/skipped incoming like remained in count")
	}
	var pending int64
	q.must(q.db.Model(&models.Notification{}).Where("kind = ?", "like").Count(&pending).Error)
	if pending != 0 {
		t.Fatal("like notification waits in a debounce window")
	}
}

func TestCallbackSuccessNoticeAndCrossMessengerReportIsolation(t *testing.T) {
	t.Setenv("ADMIN_TELEGRAM_IDS", "1199")
	q := newTGQA(t)
	q.register(1041, "Анна", "female")
	q.register(1042, "Борис", "male")
	q.click(1041, "privacy:pause")
	notices := 0
	for _, m := range q.sent {
		if strings.HasSuffix(m.Method, "answerCallbackQuery") && m.Text == "Анкета на паузе" {
			notices++
		}
	}
	if notices != 1 {
		t.Fatal("successful action did not show a single callback notice")
	}
	foreign := int64(1441)
	maxUser, err := crud.CreateUser(q.db, crud.CreateUserInput{Name: "MAX", Age: 21, MaxID: &foreign, MaxContact: "+79991234567"})
	q.must(err)
	owner := q.user(1041).ID
	if _, err := crud.SubmitReport(q.db, owner, maxUser.ID, "telegram", "spam", ""); err != crud.ErrNotFound {
		t.Fatal("cross-messenger complaint accepted", err)
	}
	// A report in MAX must not appear through Telegram admin callbacks.
	var report models.Report
	q.must(q.db.Create(&models.Report{Channel: "max", TargetID: &maxUser.ID, Reason: "spam", Status: "open"}).Error)
	q.must(q.db.Where("channel = ?", "max").First(&report).Error)
	q.click(1199, fmt.Sprintf("admin:report_close:%d", report.ID))
	q.must(q.db.First(&report, report.ID).Error)
	if report.Status != "open" {
		t.Fatal("Telegram administrator changed MAX complaint")
	}
}

func TestQueuedLikeForAnsweredCardDoesNotNotifyAboutAnotherPerson(t *testing.T) {
	q := newTGQA(t)
	q.register(1051, "Анна", "female")
	q.register(1052, "Борис", "male")
	q.register(1053, "Вадим", "male")
	owner, a, b := q.user(1051), q.user(1052), q.user(1053)
	first, err := crud.SetLike(q.db, a.ID, owner.ID, true)
	q.must(err)
	_, err = crud.ReactOnce(q.db, owner.ID, a.ID, false, true)
	q.must(err)
	_, err = crud.SetLike(q.db, b.ID, owner.ID, true)
	q.must(err)
	job, err := crud.ClaimNotificationKey(q.db, "telegram", fmt.Sprintf("like:%d", first.Like.ID))
	q.must(err)
	if _, _, err := crud.NotificationUsers(q.db, job); err != crud.ErrNotFound {
		t.Fatal("answered source notification remained valid", err)
	}
	count, err := crud.IncomingLikeCount(q.db, owner.ID)
	q.must(err)
	if count != 1 {
		t.Fatal("active incoming count wrong")
	}
}
