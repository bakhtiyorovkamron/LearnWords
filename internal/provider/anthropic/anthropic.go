// Package anthropic is a minimal client for the Anthropic Messages API used to generate example sentences.
package anthropic

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"learnwords/internal/domain"
)

// endpoint is a variable only so tests can point the client at a local server.
var endpoint = "https://api.anthropic.com/v1/messages"

const (
	apiVersion   = "2023-06-01"
	DefaultModel = "claude-sonnet-4-6"
)

type Client struct {
	apiKey string
	model  string
	http   *http.Client
}

// New returns a client; the API key comes from the environment (never hardcoded).
func New(apiKey, model string) *Client {
	if model == "" {
		model = DefaultModel
	}
	return &Client{apiKey: apiKey, model: model, http: &http.Client{Timeout: 30 * time.Second}}
}

const promptTemplate = `Write one simple sentence in {{lang}} (level A1-A2) that uses the word or phrase "{{word}}" (meaning: "{{translation}}").
In "sentence_with_gap" replace the word or phrase with three underscores: ___ — exactly as it appears in the sentence. If it is inflected or has an article (for example "den Tisch" for "der Tisch"), the whole phrase as written in the sentence, article included, becomes ___.
"full_sentence" is the same sentence with the word or phrase filled in.
"gap_answer" is exactly the text that ___ replaced, as it is written in the sentence (for example "schmeckt" or "den Tisch") — replacing ___ with it must give "full_sentence" exactly.
"translation" is the translation of the full sentence in {{native}} — ONLY the translation, with no explanations in brackets and no grammar comments.
Return ONLY this JSON, without markdown or other text:
{
  "sentence_with_gap": "...",
  "full_sentence": "...",
  "gap_answer": "...",
  "translation": "..."
}`

// clean strips characters that could break out of the quoted prompt placeholders.
func clean(s string) string {
	s = strings.NewReplacer("\"", "", "\n", " ", "\r", " ").Replace(s)
	return strings.TrimSpace(s)
}

// buildPrompt: lang is the learning language of the word, nativeLang the language the sentence's
// translation is written in (the user's interface language).
func buildPrompt(lang, nativeLang, word, translation string) string {
	return strings.NewReplacer("{{word}}", clean(word), "{{translation}}", clean(translation),
		"{{lang}}", domain.Lang(lang).NameEN, "{{native}}", domain.TranslationLangName(nativeLang)).Replace(promptTemplate)
}

type request struct {
	Model     string    `json:"model"`
	MaxTokens int       `json:"max_tokens"`
	Messages  []message `json:"messages"`
}

type message struct {
	Role string `json:"role"`
	// Content is a plain string, or a list of content blocks (text, image) for vision requests.
	Content any `json:"content"`
}

type response struct {
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	// "end_turn" normally; "max_tokens" means the answer was cut off (JSON incomplete).
	StopReason string `json:"stop_reason"`
	// Usage is what the call cost in tokens: the prompt (and a prefill) in, the answer out.
	Usage struct {
		InputTokens  int `json:"input_tokens"`
		OutputTokens int `json:"output_tokens"`
	} `json:"usage"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// usage is the call's token usage as the domain counts it.
func (r response) usage() domain.AIUsage {
	return domain.AIUsage{InputTokens: r.Usage.InputTokens, OutputTokens: r.Usage.OutputTokens}
}

// Generate asks the model for an A1-A2 example sentence containing the word (a word or a short
// phrase). The sentence is in the learning language domain.LangFrom(ctx), its translation in the
// interface language domain.TranslationLangFrom(ctx).
func (c *Client) Generate(ctx context.Context, word, translation string) (domain.Example, error) {
	body, err := json.Marshal(request{
		Model:     c.model,
		MaxTokens: 400,
		Messages:  []message{{Role: "user", Content: buildPrompt(domain.LangFrom(ctx), domain.TranslationLangFrom(ctx), word, translation)}},
	})
	if err != nil {
		return domain.Example{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return domain.Example{}, err
	}
	req.Header.Set("x-api-key", c.apiKey)
	req.Header.Set("anthropic-version", apiVersion)
	req.Header.Set("content-type", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return domain.Example{}, fmt.Errorf("anthropic request: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return domain.Example{}, err
	}
	var out response
	_ = json.Unmarshal(raw, &out)
	if resp.StatusCode != http.StatusOK {
		msg := resp.Status
		if out.Error != nil {
			msg = out.Error.Message
		}
		return domain.Example{}, fmt.Errorf("anthropic api: %s", msg)
	}
	var text strings.Builder
	for _, part := range out.Content {
		if part.Type == "text" {
			text.WriteString(part.Text)
		}
	}
	return ParseExample(text.String())
}

// ParseExample extracts the JSON object from the model output, tolerating ```json fences and stray text.
func ParseExample(s string) (domain.Example, error) {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "```json")
	s = strings.TrimPrefix(s, "```")
	s = strings.TrimSuffix(s, "```")
	if i, j := strings.Index(s, "{"), strings.LastIndex(s, "}"); i >= 0 && j > i {
		s = s[i : j+1]
	}
	var ex domain.Example
	if err := json.Unmarshal([]byte(s), &ex); err != nil {
		return domain.Example{}, fmt.Errorf("parse example json: %w", err)
	}
	ex.SentenceWithGap = strings.TrimSpace(ex.SentenceWithGap)
	ex.FullSentence = strings.TrimSpace(ex.FullSentence)
	ex.Translation = strings.TrimSpace(ex.Translation)
	if ex.SentenceWithGap == "" || ex.Translation == "" {
		return domain.Example{}, errors.New("example is incomplete")
	}
	ex.GapAnswer = ResolveGapAnswer(ex.SentenceWithGap, ex.FullSentence, ex.GapAnswer)
	return ex, nil
}

// ResolveGapAnswer returns the text that "___" in gap stands for, or "" when it cannot be told.
// The model's own answer is trusted only if putting it back gives exactly full; otherwise the
// answer is what sits in full between the text before and after the gap.
func ResolveGapAnswer(gap, full, answer string) string {
	gap, full, answer = strings.TrimSpace(gap), strings.TrimSpace(full), strings.TrimSpace(answer)
	if full == "" || strings.Count(gap, "___") != 1 {
		return ""
	}
	if answer != "" && strings.Replace(gap, "___", answer, 1) == full {
		return answer
	}
	before, after, _ := strings.Cut(gap, "___")
	if len(full) < len(before)+len(after) || !strings.HasPrefix(full, before) || !strings.HasSuffix(full, after) {
		return ""
	}
	return strings.TrimSpace(full[len(before) : len(full)-len(after)])
}
