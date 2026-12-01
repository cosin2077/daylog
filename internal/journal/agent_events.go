package journal

import (
	"bufio"
	"bytes"
	"encoding/json"
	"strings"
)

// Intermediate UI/text/retry events are diagnostic evidence, never a report.
// Only a single nonempty terminal result can be committed.
func agentEvents(name string, data []byte) (result, kind string, retries int) {
	switch name {
	case "grok":
		return grokEvents(data)
	case "antigravity":
		return antigravityEvents(data)
	case "pi":
		return piEvents(data)
	}
	kind = "missing_result"
	terminal := false
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 4096), 1<<20)
	for scanner.Scan() {
		var event struct {
			Structured json.RawMessage `json:"structured_output"`
			Type       string          `json:"type"`
			Subtype    string          `json:"subtype"`
			Result     string          `json:"result"`
			Text       string          `json:"text"`
			IsError    bool            `json:"is_error"`
			ExitCode   int             `json:"exit_code"`
		}
		if json.Unmarshal(scanner.Bytes(), &event) != nil {
			continue
		}
		if event.Type == "system" && event.Subtype == "api_retry" {
			retries++
		}
		if event.Type != "result" {
			continue
		}
		if terminal {
			return "", "invalid_json", retries
		}
		terminal = true
		if event.IsError || event.ExitCode != 0 {
			kind = "agent_error"
			continue
		}
		if name == "claude" {
			if len(event.Structured) > 0 && string(event.Structured) != "null" {
				result = string(event.Structured)
			} else {
				result = event.Result
			}
		} else {
			result = event.Text
		}
		if strings.TrimSpace(result) != "" {
			kind = ""
		}
	}
	if scanner.Err() != nil {
		return "", "output_limit", retries
	}
	return result, kind, retries
}

func grokEvents(data []byte) (result, kind string, retries int) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return "", "missing_result", 0
	}
	var resp struct {
		Text       string `json:"text"`
		StopReason string `json:"stopReason"`
		Error      string `json:"error"`
	}
	if err := json.Unmarshal(trimmed, &resp); err != nil {
		// Fallback: scan lines from the bottom in case stdout has log lines before JSON.
		if idx := bytes.IndexByte(trimmed, '{'); idx > 0 {
			if err2 := json.Unmarshal(trimmed[idx:], &resp); err2 != nil {
				return "", "invalid_json", 0
			}
		} else {
			return "", "invalid_json", 0
		}
	}
	if strings.TrimSpace(resp.Error) != "" || resp.StopReason == "error" || resp.StopReason == "max_turn_requests" {
		return "", "agent_error", 0
	}
	if strings.TrimSpace(resp.Text) == "" {
		return "", "missing_result", 0
	}
	return resp.Text, "", 0
}

func antigravityEvents(data []byte) (result, kind string, retries int) {
	kind = "missing_result"
	terminal := false
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 4096), 1<<20)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var env struct {
			Event  string `json:"event"`
			Status string `json:"status"`
			Resp   string `json:"response"`
			Error  string `json:"error"`
			Result *struct {
				Status   string `json:"status"`
				Response string `json:"response"`
				Error    string `json:"error"`
			} `json:"result"`
		}
		if json.Unmarshal(line, &env) != nil {
			continue
		}
		if env.Event == "result" && env.Result != nil {
			if terminal {
				return "", "invalid_json", retries
			}
			terminal = true
			if strings.EqualFold(env.Result.Status, "ERROR") || strings.TrimSpace(env.Result.Error) != "" {
				kind = "agent_error"
				continue
			}
			if strings.TrimSpace(env.Result.Response) != "" {
				result = env.Result.Response
				kind = ""
			}
			continue
		}
		if env.Event == "" && env.Status != "" {
			if terminal {
				return "", "invalid_json", retries
			}
			terminal = true
			if strings.EqualFold(env.Status, "ERROR") || strings.TrimSpace(env.Error) != "" {
				kind = "agent_error"
				continue
			}
			if strings.TrimSpace(env.Resp) != "" {
				result = env.Resp
				kind = ""
			}
		}
	}
	if scanner.Err() != nil {
		return "", "output_limit", retries
	}
	return result, kind, retries
}

func piEvents(data []byte) (result, kind string, retries int) {
	kind = "missing_result"
	type contentBlock struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	type piMessage struct {
		Role         string         `json:"role"`
		Content      []contentBlock `json:"content"`
		StopReason   string         `json:"stopReason"`
		ErrorMessage string         `json:"errorMessage"`
	}
	extractText := func(msg piMessage) (string, bool) {
		if msg.StopReason == "error" || strings.TrimSpace(msg.ErrorMessage) != "" {
			return "", true
		}
		var parts []string
		for _, blk := range msg.Content {
			if blk.Type == "text" && strings.TrimSpace(blk.Text) != "" {
				parts = append(parts, blk.Text)
			}
		}
		return strings.Join(parts, "\n"), false
	}
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 4096), 2<<20)
	var lastText string
	var sawError bool
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var ev struct {
			Type     string      `json:"type"`
			Message  *piMessage  `json:"message"`
			Messages []piMessage `json:"messages"`
		}
		if json.Unmarshal(line, &ev) != nil {
			continue
		}
		switch ev.Type {
		case "turn_end", "message_end":
			if ev.Message != nil && ev.Message.Role == "assistant" {
				text, isErr := extractText(*ev.Message)
				if isErr {
					sawError = true
				} else if strings.TrimSpace(text) != "" {
					lastText = text
				}
			}
		case "agent_end":
			for i := len(ev.Messages) - 1; i >= 0; i-- {
				if ev.Messages[i].Role == "assistant" {
					text, isErr := extractText(ev.Messages[i])
					if isErr {
						sawError = true
					} else if strings.TrimSpace(text) != "" {
						lastText = text
					}
					break
				}
			}
		}
	}
	if scanner.Err() != nil {
		return "", "output_limit", retries
	}
	if sawError {
		return "", "agent_error", retries
	}
	if strings.TrimSpace(lastText) == "" {
		return "", "missing_result", retries
	}
	return lastText, "", retries
}
