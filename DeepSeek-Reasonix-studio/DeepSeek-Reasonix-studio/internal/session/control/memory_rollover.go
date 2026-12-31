package control

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
	"unicode/utf8"

	"reasonix/internal/contract/event"
	"reasonix/internal/contract/provider"
	"reasonix/internal/runtime/constraints"
	"reasonix/internal/state/memory"
)

// proposeRolloverMemoryCandidates turns explicit durable preferences stated in
// the conversation into held memory suggestions at rollover. It never writes
// memory itself: in ask-first mode each candidate waits for the user through
// the same suggestion book the remember tool uses; in other modes (or with
// memory disabled) it does nothing. Candidates already present in active memory
// or already held are skipped.
func (c *Controller) proposeRolloverMemoryCandidates(msgs []provider.Message) int {
	if c == nil || !c.asksBeforeRemembering() {
		return 0
	}
	entries := constraints.Preferences(msgs)
	if len(entries) == 0 {
		return 0
	}
	mem := c.memory.current()
	if mem == nil {
		return 0
	}
	existing, _ := mem.Store.List()
	var existingBodies []string
	for _, m := range existing {
		existingBodies = append(existingBodies, strings.ToLower(m.Body))
	}
	for _, h := range c.memory.book.list() {
		existingBodies = append(existingBodies, strings.ToLower(h.Memory.Body))
	}
	held := 0
	for _, text := range entries {
		lower := strings.ToLower(text)
		dup := false
		for _, body := range existingBodies {
			b := strings.TrimSpace(body)
			if b != "" && (strings.Contains(b, lower) || strings.Contains(lower, b)) {
				dup = true
				break
			}
		}
		if dup {
			continue
		}
		title := truncateRunes(text, 48)
		body := truncateRunes(text, 600)
		fact := memory.Memory{
			Name:        "pref-" + preferenceSlug(text),
			Title:       title,
			Description: "User preference: " + truncateRunes(text, 120),
			Type:        memory.TypeUser,
			Scope:       memory.FactScopeProject,
			Body:        body,
		}
		if _, ok := c.SuggestMemory(fact); ok {
			held++
			existingBodies = append(existingBodies, lower)
		}
	}
	if held > 0 {
		c.sink.Emit(event.Event{
			Kind: event.Notice, Level: event.LevelInfo,
			Text: "held " + strconv.Itoa(held) + " durable preference(s) from this conversation as memory suggestions for review",
		})
	}
	return held
}

func preferenceSlug(text string) string {
	sum := sha256.Sum256([]byte(strings.Join(strings.Fields(text), " ")))
	return hex.EncodeToString(sum[:4])
}

func truncateRunes(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	r := []rune(s)
	return string(r[:max]) + "…"
}
