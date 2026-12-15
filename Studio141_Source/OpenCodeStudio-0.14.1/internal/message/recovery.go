package message

// InterruptPending labels unknown outcomes without claiming completion or replay.
func InterruptPending(messages []DisplayMessage) {
	for i := range messages {
		for j := range messages[i].Content {
			p := &messages[i].Content[j]
			switch s := p.State.(type) {
			case map[string]string:
				if s["status"] == "running" || s["status"] == "pending" {
					s["status"] = "interrupted"
				}
			case map[string]any:
				if s["status"] == "running" || s["status"] == "pending" {
					s["status"] = "interrupted"
				}
			}
		}
	}
}
