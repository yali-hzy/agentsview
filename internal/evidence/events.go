package evidence

import (
	"encoding/json"
	"maps"
	"strings"
)

func toolStatus(m Object) any {
	if v := m["status"]; v != nil {
		return v
	}
	if failed, ok := m["isError"].(bool); ok {
		if failed {
			return "failed"
		}
		return "succeeded"
	}
	return nil
}

func projectMessage(m Object, emit func(payload)) {
	role := str(m["role"])
	content := first(m, "content", "text")
	if role == "tool" || role == "toolResult" {
		emit(ToolResult{first(m, "toolCallId", "tool_call_id"), content, toolStatus(m)})
		return
	}
	emit(Message{role, content})
	if v := first(m, "reasoning_content", "reasoning", "thinking"); v != nil {
		emit(Reasoning{v})
	}
	if v := first(m, "usage", "tokens"); v != nil {
		emit(Usage{v})
	}
	blocks, _ := content.([]any)
	for _, v := range blocks {
		b := object(v)
		switch str(b["type"]) {
		case "thinking", "reasoning":
			emit(Reasoning{b})
		case "toolCall", "tool_use":
			emit(ToolCall{first(b, "id", "callId"), b["name"], first(b, "arguments", "input")})
		case "tool":
			projectTool(b, emit)
		case "tool_result":
			emit(ToolResult{b["tool_use_id"], b["content"], toolStatus(b)})
		}
	}
	calls := m["tool_calls"]
	if t, ok := calls.(string); ok {
		var a []any
		if json.Unmarshal([]byte(t), &a) == nil {
			calls = a
		}
	}
	if items, ok := calls.([]any); ok {
		for _, v := range items {
			c := object(v)
			f := object(c["function"])
			if f == nil {
				f = c
			}
			emit(ToolCall{first(c, "id", "callId"), f["name"], first(f, "arguments", "args")})
		}
	}
}

func projectTool(m Object, emit func(payload)) {
	state := object(m["state"])
	id := first(m, "callID", "id")
	emit(ToolCall{id, first(m, "tool", "name"), state["input"]})
	switch str(state["status"]) {
	case "completed", "error", "failed", "declined":
		emit(ToolResult{id, first(state, "output", "content", "error"), state["status"]})
	}
}

// Only native record types and structured status fields establish effects.
func (s *Snapshot) project(ref int, m Object, table string) {
	native := str(m["type"])
	stamp := first(m, "timestamp", "created_at", "time", "time_created")
	if stamp == nil && table == "messages" {
		stamp = m["created_at"]
	}
	outer := native
	data := m
	switch s.Session.Harness {
	case "codex":
		if p := object(m["payload"]); p != nil {
			data = p
			native = str(p["type"])
			if native == "" && p["role"] != nil {
				native = "message"
			}
		}
	case "dsh":
		if p := object(m["data"]); p != nil {
			data = p
		}
	case "hermes":
		if table == "messages" {
			native = "message"
		}
	case "opencode":
		if a, err := parseJSON([]byte(str(m["data"]))); err == nil {
			data = a
		}
		switch table {
		case "message":
			native = "message"
		case "session_message":
			native = "message"
			data = maps.Clone(data)
			data["role"] = m["type"]
		case "part":
			native = str(data["type"])
		}
	}
	name := native
	if outer != "" && outer != native {
		name = outer + "/" + native
	}
	if table != "" {
		name = table + "/" + name
	}
	emitted := 0
	emit := func(p payload) { s.event(ref, name, stamp, m, p); emitted++ }
	switch native {
	case "assistant/chunk":
		chunk := object(data["chunk"])
		switch str(chunk["type"]) {
		case "text-delta":
			emit(Message{"assistant", chunk})
		case "reasoning-delta":
			emit(Reasoning{chunk})
		case "usage":
			emit(Usage{chunk["usage"]})
		}
	case "item_started", "item_completed":
		item := object(data["item"])
		switch str(item["type"]) {
		case "FileChange", "fileChange", "file_change":
			emit(FileChange{item, item["status"]})
		}
	case "ERROR_MESSAGE":
		emit(Error{data})
	case "RUN_COMMAND", "VIEW_FILE", "LIST_DIRECTORY", "GREP_SEARCH", "SEARCH_WEB", "READ_URL_CONTENT", "CODE_ACTION":
		emit(antigravityResult(data))
	case "message", "assistant/message", "developer/message", "user/message", "system/message":
		body := object(data["message"])
		if body == nil {
			body = data
		}
		projectMessage(body, emit)
	case "user_message", "agent_message":
		role := "assistant"
		if native == "user_message" {
			role = "user"
		}
		emit(Message{role, first(data, "message", "text")})
	case "USER_INPUT", "PLANNER_RESPONSE", "CONVERSATION_HISTORY":
		role := map[string]string{"USER_INPUT": "user", "PLANNER_RESPONSE": "assistant", "CONVERSATION_HISTORY": "system"}[native]
		msg := Object{"role": role, "content": data["content"], "tool_calls": data["tool_calls"], "thinking": data["thinking"]}
		projectMessage(msg, emit)
	case "function_call", "custom_tool_call", "tool/call", "tool_call":
		emit(ToolCall{first(data, "call_id", "callId", "id"), data["name"], first(data, "arguments", "input", "args")})
	case "function_call_output", "custom_tool_call_output", "tool/result", "tool_result":
		body := object(data["message"])
		if body == nil {
			body = data
		}
		emit(ToolResult{first(body, "call_id", "callId", "toolCallId", "tool_call_id"), first(body, "output", "content", "result"), toolStatus(body)})
	case "tool":
		projectTool(data, emit)
	case "fileChange", "file_change", "workspace/changes", "patch", "patch_apply_begin", "patch_apply_end", "turn_diff":
		stage := first(data, "status", "stage")
		if stage == nil && native == "patch_apply_begin" {
			stage = "proposed"
		}
		if stage == nil && native == "patch_apply_end" {
			if done, ok := data["success"].(bool); ok {
				if done {
					stage = "succeeded"
				} else {
					stage = "failed"
				}
			}
		}
		emit(FileChange{data, stage})
	case "approval/asked", "approval/decided", "permission", "request_permissions":
		emit(Permission{data})
	case "branch", "branch_summary", "fork":
		emit(Branch{data})
	case "compaction", "compacted", "context_compacted", "compaction/start", "compaction/end", "compaction/summary":
		emit(Compaction{data})
	case "reasoning", "text-chunks", "reasoning-chunks", "agent_reasoning":
		if native == "text-chunks" {
			emit(Message{"assistant", data})
		} else {
			emit(Reasoning{data})
		}
	case "token_count", "usage":
		emit(Usage{data})
	case "attachment", "file":
		emit(Attachment{data})
	case "error", "turn_error":
		emit(Error{data})
	case "text":
		emit(Message{str(data["role"]), data["text"]})
	}
	if emitted == 0 {
		emit(Unknown{strings.Trim(name, "/")})
	}
}
