package web

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"time"

	"github.com/FlyMater/keenetic-smb-ui-tm/internal/samba"
)

type smbConflictSelection struct {
	ID    string `json:"id"`
	IP    string `json:"ip"`
	Ports string `json:"ports"`
}

func (s *Server) handleSMBConflicts(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	cfg := s.cfg.Snapshot()
	if ip := r.URL.Query().Get("ip"); ip != "" {
		cfg.SMB.ListenIP = ip
	}
	if ports := r.URL.Query().Get("ports"); ports != "" {
		cfg.SMB.Ports = ports
	}
	report, err := s.smb.InspectConflicts(ctx, &cfg, true)
	if err != nil {
		tmError(w, err, http.StatusUnprocessableEntity)
		return
	}
	writeSMBConflicts(w, report, cfg.SMB.ListenIP, cfg.SMB.Ports, cfg.Web.ReadOnly)
}

func writeSMBConflicts(w http.ResponseWriter, report samba.SMBConflicts, ip, ports string, readOnly bool) {
	if readOnly {
		report.ID = ""
	} else if report.ID != "" {
		selection, _ := json.Marshal(smbConflictSelection{report.ID, ip, ports})
		report.ID = base64.RawURLEncoding.EncodeToString(selection)
	}
	writeJSON(w, report)
}

func (s *Server) handleResolveSMBConflict(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var request struct {
		ID string `json:"id"`
	}
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
	decoder.DisallowUnknownFields()
	if media != "application/json" || decoder.Decode(&request) != nil || decoder.Decode(new(any)) != io.EOF {
		tmError(w, errors.New("Invalid Samba conflict request"), http.StatusBadRequest)
		return
	}
	var selection smbConflictSelection
	raw, err := base64.RawURLEncoding.DecodeString(request.ID)
	if err != nil || json.Unmarshal(raw, &selection) != nil || selection.ID == "" {
		tmError(w, errors.New("Invalid Samba conflict request"), http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(s.ctx, 15*time.Second)
	defer cancel()
	cfg := s.cfg.Snapshot()
	cfg.SMB.ListenIP, cfg.SMB.Ports = selection.IP, selection.Ports
	if err := s.smb.ResolveConflicts(ctx, &cfg, selection.ID); err != nil {
		tmError(w, err, http.StatusConflict)
		return
	}
	report, err := s.smb.InspectConflicts(ctx, &cfg, true)
	if err != nil {
		tmError(w, err, http.StatusUnprocessableEntity)
		return
	}
	writeSMBConflicts(w, report, cfg.SMB.ListenIP, cfg.SMB.Ports, false)
}
