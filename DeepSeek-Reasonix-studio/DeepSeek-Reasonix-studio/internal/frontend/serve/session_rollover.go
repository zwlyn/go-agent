package serve

import "net/http"

func (s *Server) sessionRollover(w http.ResponseWriter, r *http.Request) {
	s.bindMu.Lock()
	defer s.bindMu.Unlock()
	path, err := s.ctl().Rollover()
	if err != nil {
		refuseBranchAt(w, err)
		return
	}
	writeJSON(w, struct {
		Path string `json:"path"`
	}{Path: path})
}
