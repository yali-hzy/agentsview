package evidence

import "fmt"

func eventNotes(events []Event) map[int]string {
	notes := map[int]string{}
	calls := map[string]int{}
	for _, e := range events {
		switch p := e.Payload.(type) {
		case *ToolCall:
			notes[e.Order] = "已请求，结果未知"
			if id := str(p.ID); id != "" {
				calls[id] = e.Order
			}
		case *ToolResult:
			note := "工具已返回，执行状态未知"
			if p.Status != nil {
				note = fmt.Sprintf("工具报告 %v", p.Status)
			}
			notes[e.Order] = note
			if order, ok := calls[str(p.ID)]; ok {
				notes[order] = fmt.Sprintf("工具返回见事件 %d", e.Order)
				delete(calls, str(p.ID))
			}
		case *FileChange:
			if p.Stage == nil {
				notes[e.Order] = "来源未标明变更阶段"
			} else {
				notes[e.Order] = fmt.Sprintf("来源记录的阶段 %v", p.Stage)
			}
		}
	}
	return notes
}
