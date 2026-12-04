package webgui

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/MoeForge/moego/json"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/chiphalo/adminhelper"
)

type scheduledTestHelper struct {
	called chan string
}

func (h scheduledTestHelper) Call(_ context.Context, op string, payload map[string]any) (map[string]any, error) {
	model, _ := payload["model"].(string)
	h.called <- op + ":" + model
	return map[string]any{"ok": true, "http_status": float64(200), "duration_ms": float64(23)}, nil
}

func TestScheduledTasksCRUDAndWorker(t *testing.T) {
	fixture, now := fixtureServer(t)
	opts := fixture.options
	opts.ScheduledTests = true
	h := scheduledTestHelper{make(chan string, 5)}
	opts.Helper = h
	s, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	token, err := s.auth.login("local", "fixture-password")
	if err != nil {
		t.Fatal(err)
	}
	request := func(method, suffix, data string, auth, csrf bool, want int) []testTask {
		t.Helper()
		req := httptest.NewRequest(method, "/gui/api/test-tasks"+suffix, strings.NewReader(data))
		req.Header.Set("Origin", opts.Origin)
		if auth {
			req.AddCookie(&http.Cookie{Name: "cpa_session", Value: token})
		}
		if csrf {
			req.Header.Set("X-CSRF-Token", s.auth.csrf(token))
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s: got %d %s, want %d", method, suffix, w.Code, w.Body, want)
		}
		if want != 200 {
			return nil
		}
		var result struct {
			Tasks []testTask `json:"tasks"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || result.Tasks == nil {
			t.Fatalf("invalid task list: %s", w.Body)
		}
		return result.Tasks
	}
	const disabled = `{"model":"claude/fixture","interval_minutes":1,"enabled":false}`
	const enabled = `{"model":"claude/fixture","interval_minutes":1,"enabled":true}`
	request("GET", "", "", false, false, 401)
	request("POST", "", enabled, true, false, 403)
	request("POST", "", strings.Replace(enabled, ":1,", ":0.5,", 1), true, true, 400)
	rows := request("POST", "", disabled, true, true, 200)
	id := "/" + rows[0].ID
	rows = request("POST", "", strings.Replace(disabled, ":1,", ":2,", 1), true, true, 200)
	if len(rows) != 2 || rows[0].ID == rows[1].ID || rows[0].Interval != 1 || rows[1].Interval != 2 || rows[0].Model != rows[1].Model {
		t.Fatalf("adding another test for the same model replaced the first: %+v", rows)
	}
	secondID := rows[1].ID
	if row, _, err := s.testTasks.claim(now.Add(48 * time.Hour)); err != nil || row.ID != "" {
		t.Fatal("disabled task was claimed")
	}
	rows = request("PUT", id, enabled, true, true, 200)
	due := now.Add(time.Minute)
	if rows[0].NextAt != due.Unix() {
		t.Fatal("first test should wait a full interval")
	}
	if row, _, err := s.testTasks.claim(due.Add(-time.Second)); err != nil || row.ID != "" {
		t.Fatal("worker claimed an early task")
	}
	*now = due.Add(5 * time.Minute)
	// Restart before the first test. One overdue call is sent, never a burst of backfill.
	s, err = New(opts)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); s.RunScheduledTests(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	select {
	case got := <-h.called:
		if got != "run_scheduled_test:claude/fixture" {
			t.Fatal(got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not run the overdue job")
	}
	cancel()
	<-done
	rows = request("GET", "", "", true, false, 200)
	if got := rows[0]; got.HTTPStatus != 200 || got.DurationMS != 23 || got.LastAt != now.Unix() || got.NextAt != now.Add(time.Minute).Unix() {
		t.Fatalf("incorrect result: %+v", got)
	}
	if len(h.called) != 0 {
		t.Fatal("worker replayed an overdue interval")
	}
	rows = request("PUT", id, disabled, true, true, 200)
	if rows[0].Enabled || rows[0].NextAt != 0 || rows[0].Result != "ok" {
		t.Fatalf("pausing did not preserve the last result: %+v", rows[0])
	}
	if rows := request("DELETE", id, "", true, true, 200); len(rows) != 1 || rows[0].ID != secondID || rows[0].Interval != 2 {
		t.Fatal("deleting one task did not preserve the other")
	}
	restored, err := New(opts)
	if err != nil || restored.testTasks == nil || len(restored.testTasks.rows) != 1 || restored.testTasks.rows[0].ID != secondID {
		t.Fatal("remaining task did not persist")
	}
}

func TestScheduledTaskBudgetLimitedResultSurvivesReload(t *testing.T) {
	fixture, now := fixtureServer(t)
	opts := fixture.options
	opts.ScheduledTests = true
	opts.Helper = probeHelperFunc(func(_ context.Context, _ string, _ map[string]any) (map[string]any, error) {
		return map[string]any{
			"ok": false, "outcome": adminhelper.ScheduledTestBudgetLimited,
			"http_status": float64(200), "duration_ms": float64(1493),
		}, nil
	})
	s, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	row := testTask{
		ID: "0123456789abcdef01234567", LastAt: now.Unix(), Result: "running",
		NextAt: now.Add(time.Minute).Unix(), testSchedule: testSchedule{Model: "claude/fixture", Interval: 1, Enabled: true},
	}
	if err := s.testTasks.save([]testTask{row}); err != nil {
		t.Fatal(err)
	}
	s.executeTestTask(t.Context(), row)
	reloaded, err := loadTestTasks(s.testTasks.path)
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded.rows[0]; got.Result != adminhelper.ScheduledTestBudgetLimited ||
		got.Error != "" || got.HTTPStatus != 200 || got.DurationMS != 1493 || got.NextAt != row.NextAt {
		t.Fatalf("inconclusive result was lost or scheduled again: %+v", got)
	}
}
