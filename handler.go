package selfupdater

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"
)

// StatusHandler returns an http.HandlerFunc that reports the cached updater
// status as JSON. The request method is not restricted so it can be used both
// as a read endpoint and behind routers that only dispatch on path.
func (u *Updater) StatusHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, u.Status())
	}
}

// CheckHandler returns an http.HandlerFunc that forces an update check now and
// returns the resulting status. It accepts POST only.
func (u *Updater) CheckHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()

		st, err := u.CheckNow(ctx)
		if err != nil {
			// A concurrent check/apply is a client-visible conflict; anything
			// else is an upstream (GitHub) failure reported as Bad Gateway.
			// The status is always included so clients can show the last
			// known state together with the error.
			code := http.StatusBadGateway
			if errors.Is(err, ErrUpdateInProgress) {
				code = http.StatusConflict
			}
			writeJSON(w, code, struct {
				Status
				Error string `json:"error"`
			}{Status: st, Error: err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, st)
	}
}

// ApplyHandler returns an http.HandlerFunc that downloads and applies the
// latest update, then schedules a restart. It accepts POST only.
//
// When the environment does not allow an in-place update (running in a
// container or the executable is not writable), it responds with
// 400 Bad Request and a JSON reason, so the caller can fall back to a manual
// update procedure.
func (u *Updater) ApplyHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}

		env := u.env
		if !env.CanSelfUpdate() {
			reason := "executable is not writable"
			if env.InContainer {
				reason = "running in a container; update by pulling the new image"
			}
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"error":           reason,
				"in_container":    env.InContainer,
				"can_self_update": false,
			})
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
		defer cancel()

		if err := u.Apply(ctx); err != nil {
			status := http.StatusInternalServerError
			switch {
			case errors.Is(err, ErrNoUpdate), errors.Is(err, ErrUpdateInProgress):
				status = http.StatusConflict
			case errors.Is(err, ErrInContainer), errors.Is(err, ErrNotWritable):
				status = http.StatusBadRequest
			}
			writeError(w, status, err.Error())
			return
		}

		// The restart is scheduled asynchronously after Apply returns, so the
		// client receives this response before the process is replaced.
		writeJSON(w, http.StatusAccepted, map[string]any{
			"status":  "restarting",
			"message": "update applied; the process is restarting",
		})
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}
