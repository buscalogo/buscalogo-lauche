package api

import (
	"context"
	"encoding/json"
	"net/http"

	"buscalogo-agent/internal/config"
	"buscalogo-agent/internal/selfupdate"
)

// SetSelfUpdater liga a atualização automática do cliente só-DNS.
func (s *Server) SetSelfUpdater(u *selfupdate.Updater) { s.selfUpdater = u }

func (s *Server) selfUpdaterReady(w http.ResponseWriter) bool {
	if s.selfUpdater == nil {
		writeErr(w, http.StatusServiceUnavailable, "atualização automática indisponível")
		return false
	}
	return true
}

func (s *Server) handleSelfUpdateStatus(w http.ResponseWriter, _ *http.Request) {
	if s.selfUpdaterReady(w) {
		writeJSON(w, http.StatusOK, s.selfUpdater.Status())
	}
}

// handleSelfUpdateCheck só dispara: baixar e instalar leva mais que um pedido HTTP, e o
// painel acompanha pelo status.
func (s *Server) handleSelfUpdateCheck(w http.ResponseWriter, _ *http.Request) {
	if !s.selfUpdaterReady(w) {
		return
	}
	go func() {
		if err := s.selfUpdater.Check(context.Background()); err != nil {
			s.buf.Warnf("atualizacao", "%v", err)
		}
	}()
	writeJSON(w, http.StatusAccepted, s.selfUpdater.Status())
}

func (s *Server) handleSelfUpdateEnabled(w http.ResponseWriter, r *http.Request) {
	if !s.selfUpdaterReady(w) {
		return
	}
	var body struct {
		Enabled *bool `json:"enabled"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&body); err != nil || body.Enabled == nil {
		writeErr(w, http.StatusBadRequest, "informe enabled")
		return
	}
	s.cfg.Update.Enabled = config.BoolPtr(*body.Enabled)
	if err := s.cfg.Save(); err != nil {
		writeErr(w, http.StatusInternalServerError, "salvar a configuração: %v", err)
		return
	}
	writeJSON(w, http.StatusOK, s.selfUpdater.Status())
}
