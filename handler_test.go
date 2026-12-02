package selfupdater

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/creativeprojects/go-selfupdate"
)

func TestStatusHandler(t *testing.T) {
	u := newTestUpdater(t)
	u.mu.Lock()
	u.status = Status{CurrentVersion: "1.0.0", LatestVersion: "1.1.0", UpdateAvailable: true}
	u.mu.Unlock()

	rec := httptest.NewRecorder()
	u.StatusHandler()(rec, httptest.NewRequest(http.MethodGet, "/status", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var st Status
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if st.LatestVersion != "1.1.0" || !st.UpdateAvailable {
		t.Fatalf("unexpected status JSON: %+v", st)
	}
}

func TestCheckHandler_MethodNotAllowed(t *testing.T) {
	u := newTestUpdater(t)
	rec := httptest.NewRecorder()
	u.CheckHandler()(rec, httptest.NewRequest(http.MethodGet, "/check", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405", rec.Code)
	}
}

func TestCheckHandler_Post(t *testing.T) {
	withFakeReleases(t, []selfupdate.SourceRelease{releaseWith("1.1.0")})
	u := newTestUpdater(t)

	rec := httptest.NewRecorder()
	u.CheckHandler()(rec, httptest.NewRequest(http.MethodPost, "/check", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var st Status
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !st.UpdateAvailable {
		t.Fatal("expected update_available = true")
	}
}

func TestApplyHandler_ContainerBadRequest(t *testing.T) {
	u := newTestUpdater(t)
	u.env = Environment{InContainer: true, Writable: true, ExecPath: "/tmp/bin"}

	rec := httptest.NewRecorder()
	u.ApplyHandler()(rec, httptest.NewRequest(http.MethodPost, "/apply", nil))

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "container") {
		t.Fatalf("expected container reason, got: %s", body)
	}
}

func TestApplyHandler_NotWritableBadRequest(t *testing.T) {
	u := newTestUpdater(t)
	u.env = Environment{InContainer: false, Writable: false, ExecPath: "/tmp/bin"}

	rec := httptest.NewRecorder()
	u.ApplyHandler()(rec, httptest.NewRequest(http.MethodPost, "/apply", nil))

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestApplyHandler_Success(t *testing.T) {
	withFakeReleases(t, []selfupdate.SourceRelease{releaseWith("1.1.0")})
	u := newTestUpdater(t)
	u.env = Environment{InContainer: false, Writable: true, ExecPath: "/tmp/bin"}
	u.applyToFunc = func(context.Context, *selfupdate.Release, string) error { return nil }
	u.restartFunc = func(string, []string) error { return nil }

	rec := httptest.NewRecorder()
	u.ApplyHandler()(rec, httptest.NewRequest(http.MethodPost, "/apply", nil))

	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "restarting") {
		t.Fatalf("expected restarting status, got: %s", rec.Body.String())
	}
}

func TestApplyHandler_InProgress(t *testing.T) {
	u := newTestUpdater(t)
	u.env = Environment{InContainer: false, Writable: true, ExecPath: "/tmp/bin"}
	// Simulate an apply already running.
	u.applying.Store(true)

	rec := httptest.NewRecorder()
	u.ApplyHandler()(rec, httptest.NewRequest(http.MethodPost, "/apply", nil))

	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409: %s", rec.Code, rec.Body.String())
	}
}

func TestCheckHandler_InProgress(t *testing.T) {
	u := newTestUpdater(t)
	// Simulate a check already running.
	u.checking.Store(true)

	rec := httptest.NewRecorder()
	u.CheckHandler()(rec, httptest.NewRequest(http.MethodPost, "/check", nil))

	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409: %s", rec.Code, rec.Body.String())
	}
}
