package ai

import (
	"encoding/json"
	"errors"
	"io"
	"strings"
)

type responsesRequest struct {
	Model        string          `json:"model"`
	Instructions string          `json:"instructions,omitempty"`
	Input        []responsesItem `json:"input"`
	Tools        []responsesTool `json:"tools,omitempty"`
	Stream       bool            `json:"stream"`
	Store        bool            `json:"store"`
}

// responsesItem is an input item: a message, a function call or its
// output. A message's content is its text, or parts with its images.
type responsesItem struct {
	Type      string  `json:"type,omitempty"`
	Role      string  `json:"role,omitempty"`
	Content   any     `json:"content,omitempty"`
	CallID    string  `json:"call_id,omitempty"`
	Name      string  `json:"name,omitempty"`
	Arguments string  `json:"arguments,omitempty"`
	Output    *string `json:"output,omitempty"`
}

type responsesTool struct {
	Type        string          `json:"type"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
	// Strict is false as the Responses API makes functions strict unless
	// told, which refuses schemas with optional properties.
	Strict bool `json:"strict"`
}

// responsesBody turns a chat into a Responses API request, not stored: the
// system messages into its instructions, tool calls and their results
// into function_call and function_call_output items.
func responsesBody(model string, messages []Message, tools []Tool) responsesRequest {
	request := responsesRequest{Model: model, Input: []responsesItem{}, Stream: true}
	var system []string
	for _, message := range messages {
		switch message.Role {
		case "system":
			if message.Content != "" {
				system = append(system, message.Content)
			}
		case "user", "assistant":
			if len(message.Images) > 0 {
				var parts []map[string]string
				if message.Content != "" {
					parts = append(parts, map[string]string{"type": "input_text", "text": message.Content})
				}
				for _, image := range message.Images {
					parts = append(parts, map[string]string{"type": "input_image", "image_url": image.DataURL()})
				}
				request.Input = append(request.Input, responsesItem{Role: message.Role, Content: parts})
			} else if message.Content != "" {
				request.Input = append(request.Input, responsesItem{Role: message.Role, Content: message.Content})
			}
			for _, call := range message.ToolCalls {
				arguments := call.Function.Arguments
				if strings.TrimSpace(arguments) == "" {
					arguments = "{}"
				}
				request.Input = append(request.Input, responsesItem{Type: "function_call", CallID: call.ID, Name: call.Function.Name, Arguments: arguments})
			}
		case "tool":
			output := message.Content
			request.Input = append(request.Input, responsesItem{Type: "function_call_output", CallID: message.ToolCallID, Output: &output})
		}
	}
	request.Instructions = strings.Join(system, "\n\n")
	for _, tool := range tools {
		request.Tools = append(request.Tools, responsesTool{"function", tool.Function.Name, tool.Function.Description, tool.Function.Parameters, false})
	}
	return request
}

// readResponsesStream reads a Responses API stream, its text to delta and
// the functions it calls to calls, nil for a chat that offers none.
func readResponsesStream(source io.Reader, delta func(string), calls *[]ToolCall) error {
	var list []ToolCall
	slots := make(map[int]int)    // a function_call item's output index to its call
	items := make(map[string]int) // and its item ID
	slot := func(index int, item string) (int, bool) {
		if at, ok := slots[index]; ok {
			return at, true
		}
		at, ok := items[item]
		return at, ok
	}
	done, err := readEvents(source, func(event, payload string) (bool, error) {
		if payload == "[DONE]" {
			return false, nil
		}
		var chunk struct {
			Type        string
			Delta       string
			Message     string
			OutputIndex int    `json:"output_index"`
			ItemID      string `json:"item_id"`
			Item        struct {
				Type, ID, Name, Arguments string
				CallID                    string `json:"call_id"`
			}
			Response struct {
				Error             *struct{ Message string }
				IncompleteDetails *struct{ Reason string } `json:"incomplete_details"`
			}
		}
		if json.Unmarshal([]byte(payload), &chunk) != nil {
			return false, errors.New("invalid response event")
		}
		if chunk.Type == "" {
			chunk.Type = event
		}
		switch chunk.Type {
		case "response.completed":
			return true, nil
		case "response.output_text.delta":
			if chunk.Delta != "" {
				delta(chunk.Delta)
			}
		case "response.output_item.added", "response.output_item.done":
			if chunk.Item.Type != "function_call" {
				break
			}
			at, ok := slot(chunk.OutputIndex, chunk.Item.ID)
			if !ok {
				var err error
				if at, err = newCall(&list, chunk.Item.CallID, chunk.Item.Name); err != nil {
					return false, err
				}
				slots[chunk.OutputIndex] = at
				if chunk.Item.ID != "" {
					items[chunk.Item.ID] = at
				}
			}
			call := &list[at]
			if chunk.Item.CallID != "" {
				call.ID = chunk.Item.CallID
			}
			if chunk.Item.Name != "" {
				call.Function.Name = Limit(chunk.Item.Name, 256)
			}
			if chunk.Item.Arguments != "" {
				call.Function.Arguments = ""
				if err := addArguments(call, chunk.Item.Arguments); err != nil {
					return false, err
				}
			}
		case "response.function_call_arguments.delta":
			at, ok := slot(chunk.OutputIndex, chunk.ItemID)
			if !ok {
				return false, errors.New("invalid tool call")
			}
			if err := addArguments(&list[at], chunk.Delta); err != nil {
				return false, err
			}
		case "response.failed":
			if chunk.Response.Error != nil && chunk.Response.Error.Message != "" {
				return false, errors.New(chunk.Response.Error.Message)
			}
			return false, errors.New("response failed")
		case "response.incomplete":
			reason := "unknown reason"
			if chunk.Response.IncompleteDetails != nil && chunk.Response.IncompleteDetails.Reason != "" {
				reason = chunk.Response.IncompleteDetails.Reason
			}
			return false, errors.New("response incomplete: " + reason)
		case "error":
			if chunk.Message != "" {
				return false, errors.New(chunk.Message)
			}
			if reason := errorMessage([]byte(payload)); reason != "" {
				return false, errors.New(reason)
			}
			return false, errors.New("provider error: " + payload)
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
