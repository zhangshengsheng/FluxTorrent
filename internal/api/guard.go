package api

// 反吸血 Guard 的管理 API（/api/guard/*）。所有变更都经过 Engine 的 Guard
// 状态机，保证记录先落盘、执行结果单独回写，并且本节点自身不可被封禁。

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/zhangshengsheng/FluxTorrent/internal/config"
	"github.com/zhangshengsheng/FluxTorrent/internal/engine"
)

func (s *Server) getGuardStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.eng.GuardStatus())
}

func (s *Server) getGuardConfig(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.eng.GuardConfig())
}

func (s *Server) putGuardConfig(w http.ResponseWriter, r *http.Request) {
	var g config.Guard
	if err := json.NewDecoder(r.Body).Decode(&g); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid guard config body")
		return
	}
	out, err := s.eng.SetGuardConfig(g)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) getGuardPeers(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.eng.GuardPeers())
}

func (s *Server) getGuardEvidence(w http.ResponseWriter, r *http.Request) {
	limit := 100
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil {
			limit = n
		}
	}
	writeJSON(w, http.StatusOK, s.eng.GuardEvidence(limit))
}

func (s *Server) getGuardBans(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.eng.GuardBans())
}

func (s *Server) getGuardBlockedIPs(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.eng.BlockedIPs())
}

func (s *Server) postGuardBan(w http.ResponseWriter, r *http.Request) {
	var in engine.GuardBanInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid ban body")
		return
	}
	ban, err := s.eng.AddGuardBan(in)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, ban)
}

func (s *Server) deleteGuardBan(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		writeErr(w, http.StatusBadRequest, "missing ban id")
		return
	}
	ban, err := s.eng.ReleaseGuardBan(id, "manual")
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, ban)
}

func (s *Server) postGuardWhitelist(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Value string `json:"value"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "body must be { \"value\": \"...\" }")
		return
	}
	list, err := s.eng.AddGuardWhitelist(body.Value)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"whitelist": list})
}

func (s *Server) deleteGuardWhitelist(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		writeErr(w, http.StatusBadRequest, "missing whitelist id")
		return
	}
	list, err := s.eng.RemoveGuardWhitelist(id)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"whitelist": list})
}

func (s *Server) postGuardMode(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Mode string `json:"mode"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "body must be { \"mode\": \"observe|aggressive|strict\" }")
		return
	}
	if _, err := s.eng.SetGuardMode(body.Mode); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.eng.GuardStatus())
}

func (s *Server) postGuardRollback(w http.ResponseWriter, r *http.Request) {
	var body struct {
		RuleID string `json:"ruleId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		writeErr(w, http.StatusBadRequest, "invalid rollback body")
		return
	}
	n := s.eng.RollbackGuardBans(body.RuleID)
	writeJSON(w, http.StatusOK, map[string]any{"released": n})
}
