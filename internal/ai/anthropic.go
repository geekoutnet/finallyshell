package ai

import (
	"encoding/json"
	"errors"
	"io"
	"strings"
)

// anthropicVersion is the version of Anthropic's API the client speaks.
const anthropicVersion = "2023-06-01"

// anthropicMaxTokens bounds a reply's length, which Anthropic requires.
const anthropicMaxTokens = 8192

type anthropicRequest struct {
	Model     string             `json:"model"`
	MaxTokens int                `json:"max_tokens"`
	System    string             `json:"system,omitempty"`
	Messages  []anthropicMessage `json:"messages"`
	Tools     []anthropicTool    `json:"tools,omitempty"`
	Stream    bool               `json:"stream"`
}

// anthropicMessage is a turn: its content a string, or blocks.
type anthropicMessage struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

type anthropicBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text,omitempty"`
	ID        string          `json:"id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Input     json.RawMessage `json:"input,omitempty"`
	ToolUseID string          `json:"tool_use_id,omitempty"`
	Content   string          `json:"content,omitempty"`
	Source    *anthropicImage `json:"source,omitempty"`
}

// anthropicImage is an image block's source, base64-encoded.
type anthropicImage struct {
	Type      string `json:"type"`
	MediaType string `json:"media_type"`
	Data      string `json:"data"`
}

type anthropicTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"input_schema"`
}

// anthropicBody turns a chat into a Messages API request: the system
// messages into its system prompt, tool calls into tool_use blocks and
// their results into tool_result blocks of the next user turn. Turns of
// the same role merge, as the API wants them to alternate.
func anthropicBody(model string, messages []Message, tools []Tool) anthropicRequest {
	type turn struct {
		role   string
		blocks []anthropicBlock
	}
	var system []string
	var turns []turn
	add := func(role string, blocks ...anthropicBlock) {
		if len(blocks) == 0 {
			return
		}
		if last := len(turns) - 1; last >= 0 && turns[last].role == role {
			turns[last].blocks = append(turns[last].blocks, blocks...)
			return
		}
		turns = append(turns, turn{role, blocks})
	}
	for _, message := range messages {
		switch message.Role {
		case "system":
			if message.Content != "" {
				system = append(system, message.Content)
			}
		case "user":
			// Images before the text, as Anthropic advises.
			var blocks []anthropicBlock
			for _, image := range message.Images {
				blocks = append(blocks, anthropicBlock{Type: "image", Source: &anthropicImage{"base64", image.MIME, image.Base64()}})
			}
			if message.Content != "" {
				blocks = append(blocks, anthropicBlock{Type: "text", Text: message.Content})
			}
			add("user", blocks...)
		case "assistant":
			var blocks []anthropicBlock
			if message.Content != "" {
				blocks = append(blocks, anthropicBlock{Type: "text", Text: message.Content})
			}
			for _, call := range message.ToolCalls {
				blocks = append(blocks, anthropicBlock{Type: "tool_use", ID: call.ID, Name: call.Function.Name, Input: toolInput(call.Function.Arguments)})
			}
			add("assistant", blocks...)
		case "tool":
			add("user", anthropicBlock{Type: "tool_result", ToolUseID: message.ToolCallID, Content: message.Content})
		}
	}
	request := anthropicRequest{Model: model, MaxTokens: anthropicMaxTokens, System: strings.Join(system, "\n\n"), Messages: []anthropicMessage{}, Stream: true}
	for _, turn := range turns {
		if turn.role == "user" && len(turn.blocks) == 1 && turn.blocks[0].Type == "text" {
			request.Messages = append(request.Messages, anthropicMessage{"user", turn.blocks[0].Text})
		} else {
			request.Messages = append(request.Messages, anthropicMessage{turn.role, turn.blocks})
		}
	}
	for _, tool := range tools {
		request.Tools = append(request.Tools, anthropicTool{tool.Function.Name, tool.Function.Description, tool.Function.Parameters})
	}
	return request
}

// toolInput is a call's arguments as the JSON object tool_use wants, {}
// when they are not one.
func toolInput(arguments string) json.RawMessage {
	var object map[string]json.RawMessage
	if json.Unmarshal([]byte(arguments), &object) != nil || object == nil {
		return json.RawMessage(`{}`)
	}
	return json.RawMessage(strings.TrimSpace(arguments))
}

// readAnthropicStream reads a Messages API stream, its text to delta and
// the tools it calls to calls, nil for a chat that offers none.
func readAnthropicStream(source io.Reader, delta func(string), calls *[]ToolCall) error {
	var list []ToolCall
	slots := make(map[int]int) // a tool_use block's index to its call
	done, err := readEvents(source, func(event, payload string) (bool, error) {
		var chunk struct {
			Type         string
			Index        int
			ContentBlock struct{ Type, ID, Name string } `json:"content_block"`
			Delta        struct {
				Type        string
				Text        string
				PartialJSON string `json:"partial_json"`
			}
		}
		if json.Unmarshal([]byte(payload), &chunk) != nil {
			return false, errors.New("invalid message event")
		}
		if chunk.Type == "" {
			chunk.Type = event
		}
		switch chunk.Type {
		case "error":
			if reason := errorMessage([]byte(payload)); reason != "" {
				return false, errors.New(reason)
			}
			return false, errors.New("provider error: " + payload)
		case "message_stop":
			return true, nil
		case "content_block_start":
			if chunk.ContentBlock.Type == "tool_use" {
				slot, err := newCall(&list, chunk.ContentBlock.ID, chunk.ContentBlock.Name)
				if err != nil {
					return false, err
				}
				slots[chunk.Index] = slot
			}
		case "content_block_delta":
			switch chunk.Delta.Type {
			case "text_delta":
				if chunk.Delta.Text != "" {
					delta(chunk.Delta.Text)
				}
			case "input_json_delta":
				slot, ok := slots[chunk.Index]
				if !ok {
					return false, errors.New("invalid tool call")
				}
				if err := addArguments(&list[slot], chunk.Delta.PartialJSON); err != nil {
					return false, err
				}
			}
		}
		return false, nil
	})
	if err != nil {
		return err
	}
	if !done {
		return io.ErrUnexpectedEOF
	}
	finishCalls(list, calls)
	return nil
}
