package evidence

// A shared native item ID and identical single-text message can establish
// that event_msg and response_item describe one message. Equal text alone
// is common in real conversations and cannot establish identity.
func mergeCodexMessages(s *Snapshot) {
	type identity struct{ id, role, text string }
	type position struct {
		outer string
		index int
	}
	seen := map[identity]position{}
	out := s.Events[:0]
	for _, e := range s.Events {
		msg, ok := e.Payload.(Message)
		raw := s.Records[e.Record].Fields
		outer := str(raw["type"])
		p := object(raw["payload"])
		id := str(first(p, "item_id", "id"))
		text := str(msg.Content)
		if blocks, ok := msg.Content.([]any); ok && len(blocks) == 1 {
			b := object(blocks[0])
			switch str(b["type"]) {
			case "input_text", "output_text", "text":
				text = str(b["text"])
			}
		}
		if ok && id != "" && text != "" && (outer == "event_msg" || outer == "response_item") {
			k := identity{id, msg.Role, text}
			if prev, exists := seen[k]; exists && prev.outer != outer {
				out[prev.index].AlsoRecorded = append(out[prev.index].AlsoRecorded, e.Record)
				delete(seen, k)
				continue
			}
			seen[k] = position{outer, len(out)}
		}
		e.Order = len(out) + 1
		out = append(out, e)
	}
	s.Events = out
}
