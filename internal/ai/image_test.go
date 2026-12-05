package ai

import (
	"encoding/json"
	"testing"
)

// TestImageBodies checks that each protocol sends a user's images in its
// own form, and a message without any as before.
func TestImageBodies(t *testing.T) {
	image := Image{MIME: "image/png", Data: []byte("png")} // cG5n
	messages := []Message{
		{Role: "system", Content: "sys"},
		{Role: "user", Content: "look", Images: []Image{image}},
		{Role: "assistant", Content: "ok"},
	}
	chat, _ := json.Marshal(completion{"m", messages, nil, true})
	sameJSON(t, "chat", chat, []byte(`{"model":"m","stream":true,"messages":[
		{"role":"system","content":"sys"},
		{"role":"user","content":[{"type":"text","text":"look"},{"type":"image_url","image_url":{"url":"data:image/png;base64,cG5n"}}]},
		{"role":"assistant","content":"ok"}]}`))

	anthropic, _ := json.Marshal(anthropicBody("m", messages, nil))
	sameJSON(t, "anthropic", anthropic, []byte(`{"model":"m","max_tokens":8192,"system":"sys","stream":true,"messages":[
		{"role":"user","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"cG5n"}},{"type":"text","text":"look"}]},
		{"role":"assistant","content":[{"type":"text","text":"ok"}]}]}`))

	responses, _ := json.Marshal(responsesBody("m", messages, nil))
	sameJSON(t, "responses", responses, []byte(`{"model":"m","instructions":"sys","stream":true,"store":false,"input":[
		{"role":"user","content":[{"type":"input_text","text":"look"},{"type":"input_image","image_url":"data:image/png;base64,cG5n"}]},
		{"role":"assistant","content":"ok"}]}`))

	if !HasImages(messages) || HasImages(messages[2:]) {
		t.Error("HasImages")
	}
	if got := EstimateMessages(messages[1:2]); got < ImageTokens {
		t.Errorf("an image's message estimated at %d tokens", got)
	}
}
