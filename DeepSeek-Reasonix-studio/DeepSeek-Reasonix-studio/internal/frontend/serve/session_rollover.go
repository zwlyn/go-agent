package serve

import (
	"errors"
	"net/http"

	"reasonix/internal/session/control"
)

func (s *Server) rolloverPolicy() (string, float64) {
	cfg, err := runtimeConfig(s.ctl())
	if err != nil {
		return "off", 0
	}
	return cfg.RolloverPolicy(currentModelRef(s.ctl()))
}

func (s *Server) sessionRollover(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Automatic bool `json:"automatic"`
	}
	if r.ContentLength != 0 && !decodeBody(w, r, &body) {
		return
	}
	s.bindMu.Lock()
	defer s.bindMu.Unlock()
	var path string
	var err error
	if body.Automatic {
		mode, ratio := s.rolloverPolicy()
		if mode == "auto" {
			path, err = s.ctl().RolloverIfDue(ratio)
		}
		if errors.Is(err, control.ErrTurnRunning) || errors.Is(err, control.ErrBranchUnavailable) {
			err = nil
			path = ""
		}
	} else {
		path, err = s.ctl().Rollover()
	}
	if err != nil {
		refuseBranchAt(w, err)
		return
	}
	writeJSON(w, struct {
		Path string `json:"path"`
	}{Path: path})
}
