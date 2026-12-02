package subtitle

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode"
)

// visionTimeout bounds one request to a vision model.
const visionTimeout = 2 * time.Minute

// genericPrompt asks a general vision model for a subtitle line.
const genericPrompt = "Transcribe the text of this subtitle image exactly. " +
	"Reply with the text only."

// Vision is a vision model on a server that speaks the OpenAI chat API
// (llama.cpp's llama-server, Ollama, LM Studio, or a cloud service). It
// settles the lines the two OCR engines read differently.
type Vision struct {
	// URL is the API base, e.g. http://127.0.0.1:11434/v1.
	URL    string `json:"url"`
	Model  string `json:"model,omitempty"`
	APIKey string `json:"api_key,omitempty"`
	// Prompt goes with each image; empty uses genericPrompt.
	Prompt string `json:"prompt,omitempty"`
}

// chatRequest is the part of an OpenAI chat request mkvauto sends.
type chatRequest struct {
	Model       string        `json:"model,omitempty"`
	Messages    []chatMessage `json:"messages"`
	Temperature float64       `json:"temperature"`
	MaxTokens   int           `json:"max_tokens"`
}

type chatMessage struct {
	Role    string     `json:"role"`
	Content []chatPart `json:"content"`
}

type chatPart struct {
	Type     string    `json:"type"`
	Text     string    `json:"text,omitempty"`
	ImageURL *imageURL `json:"image_url,omitempty"`
}

type imageURL struct {
	URL string `json:"url"`
}

// read asks the model for the text of one line.
func (v Vision) read(ctx context.Context, ink *image.Gray) (string, error) {
	var picture bytes.Buffer
	if err := png.Encode(&picture, withBorder(ink, 20)); err != nil {
		return "", fmt.Errorf("vision model: %w", err)
	}
	prompt := v.Prompt
	if prompt == "" {
		prompt = genericPrompt
	}
	body, err := json.Marshal(chatRequest{
		Model: v.Model,
		Messages: []chatMessage{{Role: "user", Content: []chatPart{
			{Type: "image_url", ImageURL: &imageURL{URL: "data:image/png;base64," +
				base64.StdEncoding.EncodeToString(picture.Bytes())}},
			{Type: "text", Text: prompt},
		}}},
		MaxTokens: 200,
	})
	if err != nil {
		return "", fmt.Errorf("vision model: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, visionTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimRight(v.URL, "/")+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("vision model: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if v.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+v.APIKey)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("vision model: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		detail, err := io.ReadAll(io.LimitReader(resp.Body, 300))
		return "", errors.Join(fmt.Errorf("vision model: %s: %s",
			resp.Status, strings.TrimSpace(string(detail))), err)
	}
	var answer struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&answer); err != nil {
		return "", fmt.Errorf("vision model answer: %w", err)
	}
	if len(answer.Choices) == 0 {
		return "", errors.New("vision model: empty answer")
	}
	return answer.Choices[0].Message.Content, nil
}

// sample is a caption-like line ("It's a test, Na'vi.") for Test.
//
//go:embed sample.png
var sample []byte

// SampleText is the text of the sample line.
const SampleText = "It's a test, Na'vi."

// sampleLine decodes the sample as black ink on white.
func sampleLine() *image.Gray {
	picture, err := png.Decode(bytes.NewReader(sample))
	if err != nil {
		panic("subtitle: bad embedded sample: " + err.Error())
	}
	gray := image.NewGray(picture.Bounds())
	draw.Draw(gray, gray.Bounds(), picture, picture.Bounds().Min, draw.Src)
	return gray
}

// Test reads a sample caption, to check the server from the settings.
func (v Vision) Test(ctx context.Context) (string, error) {
	return v.read(ctx, sampleLine())
}

// closestReading returns the candidate nearest to the vision model's
// reading. The model only judges: GLM-OCR, for one, drops commas and
// prints full-width brackets, so its own text is never used.
func closestReading(vision string, candidates ...string) string {
	target := []rune(foldReading(vision))
	best, bestScore := candidates[0], -1.0
	for _, candidate := range candidates {
		score := similarity(target, []rune(foldReading(candidate)))
		if score > bestScore {
			best, bestScore = candidate, score
		}
	}
	return best
}

// foldReading undoes the typographic variants models print: full-width
// brackets, curly quotes, runs of spaces and line breaks.
func foldReading(text string) string {
	replacer := strings.NewReplacer("（", "(", "）", ")", "‘", "'",
		"’", "'", "“", "\"", "”", "\"", "…", "...")
	return strings.Join(strings.FieldsFunc(replacer.Replace(text),
		unicode.IsSpace), " ")
}

// similarity is the share of the two texts their common subsequence
// covers (1 for equal texts).
func similarity(first, second []rune) float64 {
	if len(first)+len(second) == 0 {
		return 1
	}
	common := 0
	for _, part := range diffRunes(first, second) {
		if part.same {
			common += len(part.first)
		}
	}
	return 2 * float64(common) / float64(len(first)+len(second))
}
