package session

import "opencode-studio/internal/message"

// recoverSession preserves the existing restart safety policy.
func (s *Session) Recover() {
	// Full access never survives a restart. Interrupted runs never automatically replay.
	if s.PermissionMode == "full_access" {
		s.PermissionMode = "ask"
	}
	s.PendingDirectory = "" // do not replay an interrupted directory move
	if s.LastState == "running" {
		s.LastState = "interrupted"
		message.InterruptPending(s.Messages)
		s.Task.Interrupt()
		if s.Task != nil {
			s.Task.Epoch++
		} // observations predate restart; recheck current state
	}
}

// DiskCopy never persists full-access privileges. Caller serializes under its transaction lock.
func (s Session) DiskCopy() Session {
	if s.PermissionMode == "full_access" {
		s.PermissionMode = "ask"
	}
	return s
}
