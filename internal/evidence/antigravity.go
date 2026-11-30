package evidence

import "sort"

func antigravityResult(m Object) ToolResult {
	var status any
	if str(m["error"]) != "" {
		status = "failed"
	}
	return ToolResult{first(m, "tool_call_id", "call_id"), m, status}
}

// Step order can differ from physical line order. A generic step only carries
// a tool outcome when the preceding planner step left a call outstanding.
func (s *Snapshot) antigravitySteps(records []Record, start int) {
	refs := make([]int, 0, len(records)-start)
	for i := start; i < len(records); i++ {
		refs = append(refs, i)
	}
	sort.SliceStable(refs, func(i, j int) bool {
		return milliseconds(records[refs[i]].Fields["step_index"]) < milliseconds(records[refs[j]].Fields["step_index"])
	})
	pending := 0
	s.Events = nil
	for _, i := range refs {
		m := records[i].Fields
		kind := str(m["type"])
		if kind == "PLANNER_RESPONSE" || kind == "USER_INPUT" {
			pending = 0
		}
		if pending > 0 && (kind == "GENERIC" || kind == "ASK_QUESTION") {
			s.event(i, kind, m["created_at"], m, antigravityResult(m))
			pending--
			continue
		}
		begin := len(s.Events)
		s.project(i, m, "")
		for _, e := range s.Events[begin:] {
			switch e.Kind {
			case "tool_call":
				pending++
			case "tool_result":
				if pending > 0 {
					pending--
				}
			}
		}
	}
}
