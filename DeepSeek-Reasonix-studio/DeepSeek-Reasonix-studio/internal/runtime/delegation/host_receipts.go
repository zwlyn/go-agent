package delegation

import (
	"errors"
	"time"

	"reasonix/internal/state/sessionstore"
)

func (s *SubagentStore) saveTerminal(run *SubagentRun, status sessionstore.SubagentStatus, reason string) error {
	if s == nil || run == nil || run.Ref == "" {
		return nil
	}
	if s.parentDestroyed(run) {
		return nil
	}
	branchErr := s.ensureBranchCreatedAt(run)
	sessionErr := s.saveRunSession(run)
	meta := run.Meta
	meta.Status, meta.TerminalReason = status, reason
	meta.UpdatedAt = time.Now().UTC()
	run.Meta = meta
	return errors.Join(branchErr, sessionErr, s.saveMeta(meta))
}

// saveRunSession persists a terminal sub-agent transcript under its own
// session lease and write authority, the same ownership contract as top-level
// sessions. Sub-agent refs are unique to this run, so acquiring the lease
// cannot contend with a live parent; it keeps the write-authority probe from
// flagging the terminal save as an unleased writer.
func (s *SubagentStore) saveRunSession(run *SubagentRun) error {
	if s == nil || run == nil || run.Ref == "" || run.Session == nil {
		return nil
	}
	path := s.sessionPath(run.Ref)
	lease, err := sessionstore.TryAcquireSessionLease(path)
	if err != nil {
		return err
	}
	defer lease.Release()
	auth, err := lease.IssueWriteAuthority(sessionstore.NextSessionWriteGeneration())
	if err != nil {
		return err
	}
	prev := run.Session.WriteAuthority()
	run.Session.BindWriteAuthority(auth)
	defer func() {
		if prev != nil {
			run.Session.BindWriteAuthority(prev)
		} else {
			run.Session.ClearWriteAuthority()
		}
	}()
	return run.Session.Save(path)
}
