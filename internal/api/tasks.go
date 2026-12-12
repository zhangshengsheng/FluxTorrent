package api

// Network task ledger endpoints (engine/tasks.go).
//
//   POST   /api/tasks                {link, source?}  → submit (idempotent)
//   GET    /api/tasks                → every ledger entry, newest first
//   GET    /api/tasks/{hash}         → one entry (404 if unknown)
//   POST   /api/tasks/{hash}/retry   → reset a failed task and submit it again
//   POST   /api/tasks/{hash}/cancel  → stop it, keeping the record as history
//   DELETE /api/tasks/{hash}         → forget it (?withFiles=true deletes data)
//
// The same semantics apply to the compatibility layers (TorrServer add), so a
// client that vanishes never takes the work with it.

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/jodacame/fluxtorrent/internal/config"
)

func (s *Server) addTask(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Link   string `json:"link"`
		Source string `json:"source"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.Link) == "" {
		writeErr(w, http.StatusBadRequest, "body must be { \"link\": \"magnet:...\" | infohash }")
		return
	}
	source := body.Source
	if source == "" {
		source = "api"
	}

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	res, reused, err := s.eng.SubmitTask(ctx, body.Link, source)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	if !reused {
		s.hub.broadcast(event{Type: "added", Hash: res.Hash, Name: res.Name})
	}
	rec, _ := s.eng.TaskGet(res.Hash)
	writeJSON(w, http.StatusOK, map[string]any{
		"task":   rec,
		"reused": reused,
	})
}

func (s *Server) listTasks(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.eng.TaskList())
}

func (s *Server) getTask(w http.ResponseWriter, r *http.Request) {
	rec, ok := s.eng.TaskGet(r.PathValue("hash"))
	if !ok {
		writeErr(w, http.StatusNotFound, "task not found")
		return
	}
	writeJSON(w, http.StatusOK, rec)
}

func (s *Server) retryTask(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	rec, err := s.eng.RetryTask(ctx, r.PathValue("hash"), "api")
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	if rec != nil && rec.State == config.TaskRunning {
		s.hub.broadcast(event{Type: "added", Hash: rec.Hash, Name: rec.Name})
	}
	writeJSON(w, http.StatusOK, rec)
}

func (s *Server) deleteTask(w http.ResponseWriter, r *http.Request) {
	withFiles := r.URL.Query().Get("withFiles") == "true"
	_ = s.eng.DeleteTask(r.PathValue("hash"), withFiles)
	s.hub.broadcast(event{Type: "dropped", Hash: r.PathValue("hash")})
	w.WriteHeader(http.StatusNoContent)
}

// cancelTask stops a running task but keeps its ledger entry, so the history of
// what was submitted, and that it was cancelled, stays visible.
func (s *Server) cancelTask(w http.ResponseWriter, r *http.Request) {
	rec, ok := s.eng.CancelTask(r.PathValue("hash"))
	if !ok {
		writeErr(w, http.StatusNotFound, "task not found")
		return
	}
	s.hub.broadcast(event{Type: "dropped", Hash: rec.Hash})
	writeJSON(w, http.StatusOK, rec)
}
