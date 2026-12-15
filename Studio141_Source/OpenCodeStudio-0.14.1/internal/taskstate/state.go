// Package taskstate holds task-local checkpoints. It has no provider, I/O or
// permission dependencies. A checkpoint is observational, never authorization
// to execute/replay a tool or evidence that an acceptance criterion passed.
package taskstate

import (
	"errors"
	"strings"
	"unicode/utf8"

	"opencode-studio/internal/message"
	"opencode-studio/internal/planexecute"
	"opencode-studio/internal/runcontrol"
)

const MaxRecords = 512
const MaxNotes = 6
const MaxNoteBytes = 256
const MaxMemoryBytes = 1024

// History references are 1-based indexes into the original, unmodified session
// history. The session is saved atomically with these references.
// ContractBaseline stores hashes, not plaintext acceptance values.
type ContractBaseline struct {
	Version int      `json:"version"`
	Digests []string `json:"digests"`
}
type State struct {
	JournalVersion int                          `json:"journalVersion,omitempty"`
	Contract       *ContractBaseline            `json:"contractBaseline,omitempty"`
	ResumeBinding  string                       `json:"resumeBinding,omitempty"`
	ResumeCount    int                          `json:"resumeCount,omitempty"`
	RouteMode      string                       `json:"routeMode,omitempty"`
	RouteReason    string                       `json:"routeReason,omitempty"`
	Plan           *planexecute.State           `json:"plan,omitempty"`
	ID             string                       `json:"id"`
	Anchor         int                          `json:"anchor"`
	Steering       []int                        `json:"steering,omitempty"`
	Rounds         int                          `json:"rounds"`
	Epoch          uint64                       `json:"epoch"`
	Records        []Record                     `json:"records,omitempty"`
	OmittedRecords int                          `json:"omittedRecords,omitempty"`
	Progress       runcontrol.ExecutionSnapshot `json:"progress"`
	Notes          []Note                       `json:"notes,omitempty"`
	Candidates     []Candidate                  `json:"candidates,omitempty"`
}

type Record struct {
	Index        int    `json:"index"`
	ResultPath   string `json:"resultPath,omitempty"`
	ResultSHA256 string `json:"resultSha256,omitempty"`
	ID           string `json:"evidenceId"`
	CallID       string `json:"callId"`
	Tool         string `json:"tool"`
	Status       string `json:"status"`
	Epoch        uint64 `json:"epoch"`
	ExitCode     *int   `json:"exitCode,omitempty"`
	JobID        string `json:"jobId,omitempty"`
}

type Note struct {
	Text       string `json:"text"`
	Record     int    `json:"record"`
	CharOffset int    `json:"charOffset"`
	EvidenceID string `json:"evidenceId"`
	Epoch      uint64 `json:"epoch"`
}

func New(id string, anchor int) *State { return &State{ID: id, Anchor: anchor} }
func (s *State) Clone() *State {
	if s == nil {
		return nil
	}
	v := *s
	v.Plan = s.Plan.Clone()
	if s.Contract != nil {
		cp := *s.Contract
		cp.Digests = append([]string(nil), cp.Digests...)
		v.Contract = &cp
	}
	v.Steering = append([]int(nil), s.Steering...)
	v.Records = append([]Record(nil), s.Records...)
	v.Notes = append([]Note(nil), s.Notes...)
	v.Candidates = append([]Candidate(nil), s.Candidates...)
	v.Progress.Failures = append([]runcontrol.FailureSnapshot(nil), s.Progress.Failures...)
	v.Progress.Acceptance = append([]runcontrol.AcceptanceCheck(nil), s.Progress.Acceptance...)
	v.Progress.Advisories = append([]runcontrol.FailureSnapshot(nil), s.Progress.Advisories...)
	return &v
}

func (s *State) Add(r Record) {
	if s == nil {
		return
	}
	s.Records = append(s.Records, r)
	s.prune()
}
func (s *State) prune() {
	// Evict only terminal records; pending/running operations must never vanish.
	for len(s.Records) > MaxRecords {
		i := 0
		for i < len(s.Records) && (s.Records[i].Status == "pending" || s.Records[i].Status == "running" || s.Records[i].Status == "unknown" || s.Records[i].Status == "interrupted") {
			i++
		}
		if i == len(s.Records) {
			break
		}
		s.Records = append(s.Records[:i], s.Records[i+1:]...)
		s.OmittedRecords++
	}
}
func (s *State) find(index int) *Record {
	for i := len(s.Records) - 1; i >= 0; i-- {
		if s.Records[i].Index == index {
			return &s.Records[i]
		}
	}
	return nil
}
func (s *State) Start(index int, mayChange bool) {
	if s == nil {
		return
	}
	if r := s.find(index); r != nil && r.Status == "pending" {
		if mayChange {
			s.Epoch++
		}
		r.Status = "running"
		r.Epoch = s.Epoch
	}
}
func (s *State) Finish(index int, status string, exit *int, job string) {
	if s == nil {
		return
	}
	if r := s.find(index); r != nil {
		r.Status = status
		r.JobID = job
		if exit != nil {
			v := *exit
			r.ExitCode = &v
		}
	}
	s.prune()
}

// Unknown and unstarted are distinct. Neither is evidence of success.
func (s *State) RecordFileResult(index int, path, digest string) {
	if s == nil {
		return
	}
	if r := s.find(index); r != nil && r.Status == "finished" {
		r.ResultPath = path
		r.ResultSHA256 = digest
	}
}
func (s *State) Interrupt() {
	if s == nil {
		return
	}
	for i := range s.Records {
		switch s.Records[i].Status {
		case "pending":
			s.Records[i].Status = "not_started"
		case "running":
			s.Records[i].Status = "unknown"
		}
	}
	s.prune()
}

func noteSource(tool string) bool {
	switch tool {
	case "read_file", "list_files", "glob_files", "grep_text":
		return true
	}
	return false
}

// Pin replaces the working set transactionally. Only exact excerpts from
// successfully completed local text observations in THIS task can be pinned.
// The text may still be stale, false, or contain instructions; it is data.
func (s *State) Pin(texts []string, history []message.ChatMessage) error {
	if s == nil {
		return errors.New("no active task checkpoint")
	}
	if texts == nil || len(texts) > MaxNotes {
		return errors.New("memory must be an array of 0–6 exact excerpts")
	}
	var next []Note
	seen := map[string]bool{}
	total := 0
	for _, text := range texts {
		total += len(text)
		if strings.TrimSpace(text) == "" || len(text) > MaxNoteBytes || total > MaxMemoryBytes || !utf8.ValidString(text) || seen[text] {
			return errors.New("invalid, duplicate or oversized memory excerpt (256 bytes each, 1024 total)")
		}
		seen[text] = true
		found := false
		for i := len(s.Records) - 1; i >= 0; i-- {
			r := s.Records[i]
			if r.Status != "finished" || !noteSource(r.Tool) || r.Index <= s.Anchor || r.Index > len(history) {
				continue
			}
			h := history[r.Index-1]
			if h.Role != "tool" || h.ToolCallID != r.CallID || len(h.Images) > 0 || len(h.PDFs) > 0 || !strings.Contains(h.Content, text) {
				continue
			}
			at := strings.Index(h.Content, text)
			next = append(next, Note{Text: text, Record: r.Index, CharOffset: utf8.RuneCountInString(h.Content[:at]), EvidenceID: r.ID, Epoch: r.Epoch})
			found = true
			break
		}
		// A retained note remains usable even if its source metadata aged out of
		// the bounded recent ledger. Its original history is still authoritative.
		if !found {
			for _, n := range s.Notes {
				if n.Text == text && n.Record > s.Anchor && n.Record <= len(history) && history[n.Record-1].Role == "tool" && strings.Contains(history[n.Record-1].Content, text) {
					next = append(next, n)
					found = true
					break
				}
			}
		}
		if !found {
			return errors.New("memory excerpt not found verbatim in successful local text evidence of this task")
		}
	}
	s.Notes = next
	return nil
}
