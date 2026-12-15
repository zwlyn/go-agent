package session

import (
	"errors"
	"opencode-studio/internal/message"
	"opencode-studio/internal/taskstate"
)

type Location struct {
	Directory string `json:"directory"`
}

type Times struct {
	Archived int64 `json:"archived,omitempty"`
	Updated  int64 `json:"updated"`
}

type Diff struct {
	AfterSHA256 string `json:"-"` // executor-only post-write fingerprint

	File      string `json:"file"`
	Patch     string `json:"patch"`
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
}

type Session struct {
	PendingDirectory string                   `json:"pendingDirectory,omitempty"`
	Pinned           bool                     `json:"pinned,omitempty"`
	Unread           bool                     `json:"unread,omitempty"`
	ID               string                   `json:"id"`
	Title            string                   `json:"title"`
	Location         Location                 `json:"location"`
	Model            message.ModelRef         `json:"model"`
	Time             Times                    `json:"time"`
	Messages         []message.DisplayMessage `json:"messages"`
	History          []message.ChatMessage    `json:"history"`
	Changes          []Diff                   `json:"changes"`
	Tokens           int                      `json:"tokens"`
	Calibration      *TokenCalibration        `json:"tokenCalibration,omitempty"`
	Budget           ContextBudget            `json:"budget"`
	Checkpoint       *ConversationCheckpoint  `json:"checkpoint,omitempty"`
	Runtime          RuntimePolicy            `json:"runtime,omitempty"`
	PermissionMode   string                   `json:"permissionMode,omitempty"`
	LastState        string                   `json:"lastState,omitempty"`
	Task             *taskstate.State         `json:"taskState,omitempty"`
	Todos            []Todo                   `json:"todos,omitempty"`
	Queue            []QueuedPrompt           `json:"queue,omitempty"`
}

type ConversationCheckpoint struct {
	Through int    `json:"through"`
	Digest  string `json:"digest"`
	Model   string `json:"model"`
	Summary string `json:"summary"`
}

type TokenCalibration struct {
	Scope        string `json:"scope,omitempty"`
	Factor       int    `json:"factorPermille,omitempty"`
	Samples      int    `json:"samples,omitempty"`
	LastEstimate int    `json:"lastEstimate,omitempty"`
	LastMeasured int    `json:"lastMeasured,omitempty"`
}

type ContextBudget struct {
	PhysicalLimit     int  `json:"physicalLimit,omitempty"`
	CalibrationFactor int  `json:"calibrationFactor,omitempty"`
	Limit             int  `json:"limit"`
	Estimated         int  `json:"estimated"`
	Reserve           int  `json:"reserve"`
	Dropped           int  `json:"dropped"`
	Shortened         int  `json:"shortened"`
	Compacted         int  `json:"compacted"`
	Recovered         int  `json:"recovered,omitempty"`
	Tools             int  `json:"tools,omitempty"`
	EligibleTools     int  `json:"eligibleTools,omitempty"`
	ToolTokens        int  `json:"toolTokens,omitempty"`
	MeasuredInput     int  `json:"measuredInput,omitempty"`
	CachedInput       *int `json:"cachedInput,omitempty"`
}

type RuntimePolicy struct {
	Mode           string `json:"mode"`
	MaxRounds      int    `json:"maxRounds"`
	TaskMinutes    int    `json:"taskMinutes"`
	CommandSeconds int    `json:"commandSeconds"`
}

func (p RuntimePolicy) Defaults() RuntimePolicy {
	if p.Mode == "" {
		p.Mode = "normal"
	}
	if p.MaxRounds == 0 {
		p.MaxRounds = 64
	}
	if p.TaskMinutes == 0 {
		p.TaskMinutes = 120
	}
	if p.CommandSeconds == 0 {
		p.CommandSeconds = 300
	}
	return p
}
func (p RuntimePolicy) Validate() error {
	if p.Mode != "normal" && p.Mode != "goal" && p.Mode != "verify" && p.Mode != "planned" && p.Mode != "auto" {
		return errors.New("无效执行模式")
	}
	if p.MaxRounds < 1 || p.MaxRounds > 256 || p.TaskMinutes < 1 || p.TaskMinutes > 480 || p.CommandSeconds < 1 || p.CommandSeconds > 1800 {
		return errors.New("执行预算超出范围：轮数 1–256，任务 1–480 分钟，命令 1–1800 秒")
	}
	return nil
}

type Todo struct {
	Content string `json:"content"`
	Status  string `json:"status"`
}

type QueuedPrompt struct {
	Steering bool           `json:"steering,omitempty"`
	ID       string         `json:"id"`
	Text     string         `json:"text"`
	Created  int64          `json:"created"`
	Content  *PromptContent `json:"content,omitempty"`
}

type PromptContent struct {
	Text        string                  `json:"text"`
	ModelText   string                  `json:"modelText"`
	Attachments []message.FileSnapshot  `json:"attachments,omitempty"`
	Images      []message.ImageSnapshot `json:"images,omitempty"`
	PDFs        []message.PDFSnapshot   `json:"pdfs,omitempty"`
}
