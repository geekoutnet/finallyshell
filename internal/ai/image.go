package ai

import (
	"encoding/base64"
	"encoding/json"
)

// Image is a picture sent with a user's message, for the models that see
// them: its MIME type image/png, image/jpeg, image/gif or image/webp.
type Image struct {
	MIME string
	Data []byte
}

// Base64 is the image's data, base64-encoded.
func (image Image) Base64() string { return base64.StdEncoding.EncodeToString(image.Data) }

// DataURL is the image as a data: URL.
func (image Image) DataURL() string { return "data:" + image.MIME + ";base64," + image.Base64() }

// ImageTokens is about what an image costs a model's context.
const ImageTokens = 1600

// HasImages reports whether any of messages carries an image.
func HasImages(messages []Message) bool {
	for _, message := range messages {
		if len(message.Images) > 0 {
			return true
		}
	}
	return false
}

// MarshalJSON gives a message as chat completions take it: one with
// images has its content as parts, its text then its images.
func (message Message) MarshalJSON() ([]byte, error) {
	type plain Message
	if len(message.Images) == 0 {
		return json.Marshal(plain(message))
	}
	var parts []any
	if message.Content != "" {
		parts = append(parts, map[string]any{"type": "text", "text": message.Content})
	}
	for _, image := range message.Images {
		parts = append(parts, map[string]any{"type": "image_url", "image_url": map[string]string{"url": image.DataURL()}})
	}
	return json.Marshal(struct {
		plain
		Content []any `json:"content"`
	}{plain(message), parts})
}
