package aiconv

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Live tests fetch a real HTTP reply from each configured protocol, save the
// raw body under testdata/live, and then run it through the conversion
// pipeline. They are skipped unless the protocol's environment variables are
// set, so `go test` stays offline by default.
//
// Per protocol, set <NAME>_URL, <NAME>_KEY and <NAME>_MODEL, for example:
//
//	AICONV_CHAT_URL      default https://api.openai.com/v1/chat/completions
//	AICONV_CHAT_KEY      falls back to OPENAI_API_KEY
//	AICONV_CHAT_MODEL    default gpt-4o-mini
//
// Responses and Gemini follow the same pattern (RESPONSES_*, GEMINI_* with
// GEMINI_API_KEY or GOOGLE_API_KEY as key fallback). Anthropic uses
// ANTHROPIC_* with ANTHROPIC_API_KEY. Ollama needs no key; setting
// AICONV_OLLAMA_URL (default http://localhost:11434/api/chat) or
// AICONV_OLLAMA_MODEL enables it.
//
// The URL of a spec may point at any compatible relay. Replies land in
// testdata/live/<protocol>_<stream|reply>.txt so they can be inspected or
// replayed later.

const livePrompt = "Reply with the single word: ok"

type liveSpec struct {
	name     string
	protocol Protocol
	url      string
	key      string
	model    string
}

func liveSpecs() []liveSpec {
	env := func(name, fallback string) string {
		if v := strings.TrimSpace(os.Getenv(name)); v != "" {
			return v
		}
		return fallback
	}
	var specs []liveSpec
	add := func(name string, p Protocol, defURL, defKey, defModel string, needsKey bool) {
		key := env("AICONV_"+name+"_KEY", defKey)
		url := env("AICONV_"+name+"_URL", defURL)
		model := env("AICONV_"+name+"_MODEL", defModel)
		if needsKey && key == "" {
			return
		}
		if !needsKey && os.Getenv("AICONV_"+name+"_URL") == "" && os.Getenv("AICONV_"+name+"_MODEL") == "" {
			return
		}
		specs = append(specs, liveSpec{name: strings.ToLower(name), protocol: p, url: url, key: key, model: model})
	}
	add("CHAT", Chat, "https://api.openai.com/v1/chat/completions", os.Getenv("OPENAI_API_KEY"), "gpt-4o-mini", true)
	add("RESPONSES", Responses, "https://api.openai.com/v1/responses", os.Getenv("OPENAI_API_KEY"), "gpt-4o-mini", true)
	add("ANTHROPIC", Anthropic, "https://api.anthropic.com/v1/messages", os.Getenv("ANTHROPIC_API_KEY"), "claude-haiku-4-5", true)
	add("GEMINI", Gemini, "https://generativelanguage.googleapis.com/v1beta", geminiKey(), "gemini-2.5-flash", true)
	add("OLLAMA", Ollama, "http://localhost:11434/api/chat", "", "llama3.2", false)
	return specs
}

func geminiKey() string {
	if k := os.Getenv("GEMINI_API_KEY"); k != "" {
		return k
	}
	return os.Getenv("GOOGLE_API_KEY")
}

func (s liveSpec) request(stream bool) (*http.Request, error) {
	body, url := s.body(stream)
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	switch s.protocol {
	case Chat, Responses:
		req.Header.Set("Authorization", "Bearer "+s.key)
	case Anthropic:
		req.Header.Set("x-api-key", s.key)
		req.Header.Set("anthropic-version", "2023-06-01")
	case Gemini:
		req.Header.Set("x-goog-api-key", s.key)
	}
	return req, nil
}

func (s liveSpec) body(stream bool) ([]byte, string) {
	switch s.protocol {
	case Chat:
		b, _ := marshal(map[string]any{
			"model": s.model, "stream": stream, "max_tokens": 64,
			"messages": []any{map[string]any{"role": "user", "content": livePrompt}},
		})
		if stream {
			var m map[string]any
			_ = json.Unmarshal(b, &m)
			m["stream_options"] = map[string]any{"include_usage": true}
			b, _ = marshal(m)
		}
		return b, s.url
	case Responses:
		b, _ := marshal(map[string]any{
			"model": s.model, "stream": stream, "max_output_tokens": 64,
			"input": livePrompt,
		})
		return b, s.url
	case Anthropic:
		b, _ := marshal(map[string]any{
			"model": s.model, "stream": stream, "max_tokens": 64,
			"messages": []any{map[string]any{"role": "user", "content": livePrompt}},
		})
		return b, s.url
	case Gemini:
		b, _ := marshal(map[string]any{
			"contents": []any{map[string]any{"role": "user", "parts": []any{map[string]any{"text": livePrompt}}}},
		})
		method := "generateContent"
		if stream {
			method = "streamGenerateContent"
		}
		return b, fmt.Sprintf("%s/models/%s:%s?alt=sse", strings.TrimSuffix(s.url, "/"), s.model, method)
	default: // Ollama
		b, _ := marshal(map[string]any{
			"model": s.model, "stream": stream,
			"messages": []any{map[string]any{"role": "user", "content": livePrompt}},
		})
		return b, s.url
	}
}

// fetchLive asks the protocol for one reply and returns the raw HTTP body:
// an SSE stream, an Ollama NDJSON stream, or one JSON object.
func fetchLive(t *testing.T, s liveSpec, stream bool) []byte {
	t.Helper()
	req, err := s.request(stream)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := (&http.Client{Timeout: 180 * time.Second}).Do(req)
	if err != nil {
		t.Fatalf("%s: %v", s.name, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("%s: %v", s.name, err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("%s: HTTP %d: %s", s.name, resp.StatusCode, preview(body))
	}
	kind := "reply"
	if stream {
		kind = "stream"
	}
	if err := os.MkdirAll("testdata/live", 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join("testdata/live", fmt.Sprintf("%s_%s.txt", s.name, kind))
	if err := os.WriteFile(path, body, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("%s %s: %d bytes -> %s", s.name, kind, len(body), path)
	return body
}

func preview(body []byte) string {
	s := strings.TrimSpace(string(body))
	if len(s) > 400 {
		s = s[:400] + "…"
	}
	return s
}

// TestLiveReply fetches one non-streaming reply per configured protocol and
// converts it to every other protocol.
func TestLiveReply(t *testing.T) {
	for _, s := range liveSpecs() {
		t.Run(s.name, func(t *testing.T) {
			body := fetchLive(t, s, false)
			reply, err := DecodeReply(s.protocol, body)
			if err != nil {
				t.Fatalf("decode %s: %v\n%s", s.name, err, preview(body))
			}
			if joinTextParts(reply.Parts) == "" {
				t.Fatalf("%s: empty reply text: %+v", s.name, reply.Parts)
			}
			for _, to := range []Protocol{Chat, Responses, Anthropic, Gemini, Ollama} {
				if to == s.protocol {
					continue
				}
				out, err := ConvertReply(s.protocol, to, body, nil)
				if err != nil {
					t.Fatalf("%s→%s: %v", s.name, to, err)
				}
				if _, err := DecodeReply(to, out); err != nil {
					t.Fatalf("%s→%s output does not parse: %v\n%s", s.name, to, err, preview(out))
				}
			}
		})
	}
}

// TestLiveStream fetches one streaming reply per configured protocol, feeds
// the raw stream into ConvertStream for every other protocol, and collects
// the stream back into a Reply.
func TestLiveStream(t *testing.T) {
	for _, s := range liveSpecs() {
		t.Run(s.name, func(t *testing.T) {
			body := fetchLive(t, s, true)
			if !streamShaped(s.protocol, body) {
				t.Fatalf("%s: expected a stream, got %s", s.name, preview(body))
			}
			reply, err := DecodeReply(s.protocol, body)
			if err != nil {
				t.Fatalf("collect %s: %v\n%s", s.name, err, preview(body))
			}
			if joinTextParts(reply.Parts) == "" {
				t.Fatalf("%s: empty reply text: %+v", s.name, reply.Parts)
			}
			for _, to := range []Protocol{Chat, Responses, Anthropic, Gemini, Ollama} {
				if to == s.protocol {
					continue
				}
				var buf bytes.Buffer
				if err := ConvertStream(s.protocol, to, bytes.NewReader(body), &buf, nil); err != nil {
					t.Fatalf("%s→%s: %v", s.name, to, err)
				}
				back, err := DecodeReply(to, buf.Bytes())
				if err != nil {
					t.Fatalf("%s→%s output does not collect: %v\n%s", s.name, to, err, preview(buf.Bytes()))
				}
				if joinTextParts(back.Parts) == "" {
					t.Fatalf("%s→%s lost the text: %+v", s.name, to, back.Parts)
				}
			}
		})
	}
}
