package webgui

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/MoeForge/moego/json"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/chiphalo/adminhelper"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/chiphalo/privatefile"
	log "github.com/sirupsen/logrus"
)

const (
	maxTestTasks    = 20
	minTestInterval = 1
	maxTestInterval = 30 * 24 * 60
)

type testTask struct {
	ID string `json:"id"`
	testSchedule
	NextAt     int64  `json:"next_at,omitempty"`
	LastAt     int64  `json:"last_at,omitempty"`
	Result     string `json:"result,omitempty"`
	Error      string `json:"error,omitempty"`
	HTTPStatus int    `json:"http_status,omitempty"`
	DurationMS int64  `json:"duration_ms,omitempty"`
}

type testSchedule struct {
	Model    string `json:"model"`
	Interval int    `json:"interval_minutes"`
	Enabled  bool   `json:"enabled"`
}

func (s testSchedule) valid() bool {
	return adminhelper.ValidTestModel(s.Model) && s.Interval >= minTestInterval && s.Interval <= maxTestInterval
}

type testTasks struct {
	mu   sync.Mutex
	path string
	rows []testTask
	wake chan struct{}
}

func loadTestTasks(path string) (*testTasks, error) {
	t := &testTasks{path: path, rows: []testTask{}, wake: make(chan struct{}, 1)}
	if _, err := os.Lstat(path); os.IsNotExist(err) {
		return t, nil
	}
	raw, err := privatefile.Read(path, 64*1024, true)
	if err != nil || privatefile.Decode(raw, &t.rows) != nil || t.rows == nil || len(t.rows) > maxTestTasks {
		return nil, errors.New("scheduled test store unavailable or invalid")
	}
	seen := make(map[string]bool, len(t.rows))
	for i := range t.rows {
		row := &t.rows[i]
		id, err := hex.DecodeString(row.ID)
		if err != nil || len(id) != 12 || seen[row.ID] || !row.testSchedule.valid() || (row.NextAt > 0) != row.Enabled {
			return nil, errors.New("invalid scheduled test task")
		}
		seen[row.ID] = true
		if row.Result == "running" {
			row.Result, row.Error = "interrupted", "previous worker stopped before recording a result"
		}
	}
	return t, nil
}

// The GUI service owns this private directory. Publish configuration and
// execution state together before allowing any request to leave the scheduler.
func (t *testTasks) save(rows []testTask) error {
	f, err := os.CreateTemp(filepath.Dir(t.path), ".scheduled-tests-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	err = json.NewEncoder(f).Encode(rows)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(f.Name(), t.path)
	}
	if err != nil {
		return err
	}
	t.rows = rows
	_ = syncParent(filepath.Dir(t.path))
	return nil
}

func (t *testTasks) signal() {
	select {
	case t.wake <- struct{}{}:
	default:
	}
}

func (s *Server) scheduledTestsRoute(w http.ResponseWriter, r *http.Request, id string, body map[string]any) {
	t := s.testTasks
	if t == nil {
		reject(w, http.StatusServiceUnavailable, "scheduled tests are unavailable in this environment")
		return
	}
	var schedule testSchedule
	if r.Method == "POST" || r.Method == "PUT" {
		model, modelOK := body["model"].(string)
		minutes, minutesOK := body["interval_minutes"].(float64)
		enabled, enabledOK := body["enabled"].(bool)
		if !modelOK || !minutesOK || minutes < minTestInterval || minutes > maxTestInterval || minutes != float64(int(minutes)) || !enabledOK || len(body) != 3 {
			reject(w, 400, "model, enabled and an integer interval from 1 to 43200 minutes are required")
			return
		}
		schedule = testSchedule{Model: model, Interval: int(minutes), Enabled: enabled}
		if !schedule.valid() {
			reject(w, 400, "invalid model")
			return
		}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if id == "" && r.Method == "GET" {
		respond(w, 200, map[string]any{"tasks": t.rows})
		return
	}
	rows := slices.Clone(t.rows)
	i := slices.IndexFunc(rows, func(row testTask) bool { return row.ID == id })
	switch {
	case id == "" && r.Method == "POST":
		if len(rows) >= maxTestTasks {
			reject(w, 409, "scheduled test task limit reached")
			return
		}
		var nonce [12]byte
		if _, err := rand.Read(nonce[:]); err != nil {
			reject(w, 503, "cannot create scheduled test task")
			return
		}
		rows = append(rows, testTask{ID: hex.EncodeToString(nonce[:])})
		i = len(rows) - 1
	case id != "" && i < 0:
		reject(w, 404, "scheduled test task not found")
		return
	case id != "" && r.Method == "DELETE":
		rows = slices.Delete(rows, i, i+1)
		i = -1
	case id != "" && r.Method == "PUT":
	default:
		reject(w, 405, "method not allowed")
		return
	}
	if i >= 0 && rows[i].testSchedule != schedule {
		if rows[i].Model != schedule.Model {
			rows[i] = testTask{ID: rows[i].ID}
		}
		rows[i].testSchedule = schedule
		rows[i].NextAt = 0
		if schedule.Enabled {
			rows[i].NextAt = s.options.Now().Add(time.Duration(schedule.Interval) * time.Minute).Unix()
		}
	}
	if err := t.save(rows); err != nil {
		reject(w, 503, "cannot persist scheduled test tasks")
		return
	}
	t.signal()
	respond(w, 200, map[string]any{"tasks": t.rows})
}

// RunScheduledTests runs on the GUI service's lifetime, not a browser session.
// One worker claims at most one due task at a time.
func (s *Server) RunScheduledTests(ctx context.Context) {
	t := s.testTasks
	if t == nil {
		return
	}
	for ctx.Err() == nil {
		row, wait, err := t.claim(s.options.Now())
		if err != nil {
			log.Warn("CPA scheduled tests: unable to persist execution state")
			wait = time.Minute
		}
		if row.ID != "" {
			s.executeTestTask(ctx, row)
			continue
		}
		timer := time.NewTimer(wait)
		select {
		case <-t.wake:
		case <-ctx.Done():
		case <-timer.C:
		}
		timer.Stop()
	}
}

func (t *testTasks) claim(now time.Time) (testTask, time.Duration, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	i := -1
	for j, row := range t.rows {
		if row.Enabled && (i < 0 || row.NextAt < t.rows[i].NextAt) {
			i = j
		}
	}
	if i < 0 {
		return testTask{}, time.Hour, nil
	}
	row := t.rows[i]
	if wait := time.Unix(row.NextAt, 0).Sub(now); wait > 0 {
		return testTask{}, wait, nil
	}
	row.NextAt = now.Add(time.Duration(row.Interval) * time.Minute).Unix()
	row.LastAt, row.Result = now.Unix(), "running"
	row.Error, row.HTTPStatus, row.DurationMS = "", 0, 0
	rows := slices.Clone(t.rows)
	rows[i] = row
	if err := t.save(rows); err != nil {
		return testTask{}, 0, err
	}
	return row, 0, nil
}

func (s *Server) executeTestTask(ctx context.Context, row testTask) {
	run, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	result, err := s.options.Helper.Call(run, "run_scheduled_test", map[string]any{"model": row.Model})
	t := s.testTasks
	t.mu.Lock()
	defer t.mu.Unlock()
	i := slices.IndexFunc(t.rows, func(current testTask) bool {
		return current.ID == row.ID && current.Model == row.Model && current.LastAt == row.LastAt && current.Result == "running"
	})
	if i < 0 {
		return
	}
	rows := slices.Clone(t.rows)
	last := &rows[i]
	switch {
	case err == nil && result["ok"] == true:
		last.Result = "ok"
	case err == nil && result["ok"] == false && result["outcome"] == adminhelper.ScheduledTestBudgetLimited && result["http_status"] == float64(http.StatusOK):
		last.Result = adminhelper.ScheduledTestBudgetLimited
	default:
		last.Result = "failed"
		last.Error, _ = result["error"].(string)
		if err != nil || last.Error == "" {
			last.Error = "test helper unavailable"
		}
		if ctx.Err() != nil {
			last.Result, last.Error = "interrupted", "worker stopped before recording a result"
		}
	}
	if status, _ := result["http_status"].(float64); status >= 100 && status <= 599 {
		last.HTTPStatus = int(status)
	}
	if ms, _ := result["duration_ms"].(float64); ms >= 0 && ms <= 35000 {
		last.DurationMS = int64(ms)
	}
	last.Error = strings.TrimSpace(last.Error)
	if err := t.save(rows); err != nil {
		log.Warn("CPA scheduled tests: unable to persist test result")
	}
}
