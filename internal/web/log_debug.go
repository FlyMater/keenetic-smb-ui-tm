package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"
)

var errSMBDebugSessions = errors.New("Samba имеет активные подключения или их не удалось проверить. Повторите позже.")

func (s *Server) handleLogDebug(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
	case http.MethodPatch:
		var input struct {
			Enabled *bool `json:"enabled"`
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&input); err != nil || input.Enabled == nil || decoder.Decode(new(any)) != io.EOF {
			tmError(w, errors.New("Укажите допустимое состояние расширенного режима."), http.StatusBadRequest)
			return
		}
		if s.cfg.SMB.DebugLogging != *input.Enabled {
			if err := s.setLogDebug(*input.Enabled); err != nil {
				status := http.StatusInternalServerError
				if errors.Is(err, errSMBDebugSessions) {
					status = http.StatusConflict
				}
				tmError(w, err, status)
				return
			}
		}
	default:
		w.Header().Set("Allow", "GET, PATCH")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, map[string]bool{"enabled": s.cfg.SMB.DebugLogging, "readonly": s.cfg.Web.ReadOnly})
}

func (s *Server) setLogDebug(enabled bool) error {
	old := s.cfg.Snapshot()
	next := old.Snapshot()
	next.SMB.DebugLogging = enabled
	tx, err := tmTransaction(&old)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(s.ctx, 30*time.Second)
	defer cancel()
	return s.applySMBSettings(ctx, &old, &next, tx, s.installSMBSettings)
}
