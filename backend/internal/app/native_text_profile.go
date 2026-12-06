package app

import (
	"bytes"
	"encoding/json"
)

// native_text_profile.go validates the first native profile's text request boundary.
// A byte ceiling alone cannot bound the cost of remotely fetched images, audio or
// files. The admitted profile therefore permits ordinary text and client-executed
// function calls, rejecting media-bearing and unknown message content shapes before
// a durable request slot or upstream operation is created. Reviewed reasoning
// choices remain subject to the total completion bound enforced by admission.

// nativeTextMessages accepts the text and client-tool shapes used by qualified CLIs.
// The ordinary Chat Completions parser still owns semantic protocol validation.
// This guard excludes content that can consume resources outside the byte/token
// ceiling, while null assistant content remains valid for a client function call.
func nativeTextMessages(raw json.RawMessage) bool {
	var messages []map[string]json.RawMessage
	if json.Unmarshal(raw, &messages) != nil || len(messages) == 0 {
		return false
	}
	for _, message := range messages {
		var role string
		if json.Unmarshal(message["role"], &role) != nil {
			return false
		}
		switch role {
		case "system", "developer", "user", "assistant", "tool", "function":
		default:
			return false
		}
		for key := range message {
			switch key {
			case "role", "content", "name", "tool_calls", "tool_call_id", "function_call", "reasoning_content":
			default:
				return false
			}
		}
		content := bytes.TrimSpace(message["content"])
		if len(content) == 0 || string(content) == "null" {
			if role != "assistant" || (message["tool_calls"] == nil && message["function_call"] == nil) {
				return false
			}
			continue
		}
		var plain string
		if len(content) > 0 && content[0] == '"' && json.Unmarshal(content, &plain) == nil {
			continue
		}
		var parts []map[string]json.RawMessage
		if json.Unmarshal(content, &parts) != nil || len(parts) == 0 {
			return false
		}
		for _, part := range parts {
			var kind, text string
			if len(part) != 2 || json.Unmarshal(part["type"], &kind) != nil || kind != "text" || json.Unmarshal(part["text"], &text) != nil {
				return false
			}
		}
	}
	return true
}

// nativeChatFields restricts the bounded profile to reviewed text request controls.
// Unknown extensions may introduce provider-billed resources outside token limits.
// Reasoning accepts only the selected profile's finite effort choices; admission
// separately bounds all generated tokens, including models with default reasoning.
func nativeChatFields(body map[string]json.RawMessage) bool {
	for field := range body {
		switch field {
		case "model", "messages", "max_tokens", "max_completion_tokens", "stream", "stream_options", "temperature", "top_p", "n", "stop", "presence_penalty", "frequency_penalty", "seed", "tools", "tool_choice", "parallel_tool_calls", "functions", "function_call", "response_format", "user", "store", "metadata", "logprobs", "top_logprobs":
		case "reasoning_effort":
			var effort string
			if json.Unmarshal(body[field], &effort) != nil {
				return false
			}
			switch effort {
			case "none", "low", "medium", "high":
			default:
				return false
			}
		default:
			return false
		}
	}
	return true
}
