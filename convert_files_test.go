package aiconv

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// This test converts the raw replies captured under testdata/live into every
// other protocol and writes the results to testdata/converted. Files are
// named <protocol>_<stream|reply>.txt by live_test.go; the output is
// <protocol>_<kind>_to_<target>.txt. With no captured files the test skips,
// so the suite still runs offline.

const (
	liveDir      = "testdata/live"
	convertedDir = "testdata/converted"
)

func TestConvertCapturedFiles(t *testing.T) {
	entries, err := os.ReadDir(liveDir)
	if err != nil || len(entries) == 0 {
		t.Skip("no captured replies; run TestLiveReply/TestLiveStream with credentials first")
	}
	ran := false
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".txt") {
			continue
		}
		from, stream, ok := capturedKind(e.Name())
		if !ok {
			t.Logf("skipping unrecognized file %s", e.Name())
			continue
		}
		ran = true
		t.Run(strings.TrimSuffix(e.Name(), ".txt"), func(t *testing.T) {
			body, err := os.ReadFile(filepath.Join(liveDir, e.Name()))
			if err != nil {
				t.Fatal(err)
			}
			convertCaptured(t, e.Name(), from, stream, body)
		})
	}
	if !ran {
		t.Skip("no captured replies; run TestLiveReply/TestLiveStream with credentials first")
	}
}

func capturedKind(name string) (Protocol, bool, bool) {
	stem := strings.TrimSuffix(name, ".txt")
	stream := strings.HasSuffix(stem, "_stream")
	if !stream && !strings.HasSuffix(stem, "_reply") {
		return "", false, false
	}
	stem = strings.TrimSuffix(stem, "_stream")
	stem = strings.TrimSuffix(stem, "_reply")
	p, err := Parse(stem)
	if err != nil {
		return "", false, false
	}
	return p, stream, true
}

// normalizeCreatedAt keeps Ollama golden files stable; the converted body
// carries the current time on every run.
var createdAt = regexp.MustCompile(`"created_at":"[^"]*"`)

func normalizeCreatedAt(body []byte) []byte {
	return createdAt.ReplaceAll(body, []byte(`"created_at":"1970-01-01T00:00:00Z"`))
}

func convertCaptured(t *testing.T, name string, from Protocol, stream bool, body []byte) {
	t.Helper()
	stem := strings.TrimSuffix(name, ".txt")
	if stream && !streamShaped(from, body) {
		t.Fatalf("%s: not a %s stream: %s", name, from, preview(body))
	}
	reply, err := DecodeReply(from, body)
	if err != nil {
		t.Fatalf("decode %s: %v\n%s", name, err, preview(body))
	}
	t.Logf("%s: %d parts, stop=%s, usage=%+v", name, len(reply.Parts), reply.Stop, reply.Usage)
	for _, to := range []Protocol{Chat, Responses, Anthropic, Gemini, Ollama} {
		if to == from {
			continue
		}
		var out []byte
		if stream {
			var buf bytes.Buffer
			if err := ConvertStream(from, to, bytes.NewReader(body), &buf, nil); err != nil {
				t.Fatalf("%s→%s: %v", from, to, err)
			}
			out = buf.Bytes()
		} else {
			out, err = ConvertReply(from, to, body, nil)
			if err != nil {
				t.Fatalf("%s→%s: %v", from, to, err)
			}
		}
		if to == Ollama {
			out = normalizeCreatedAt(out)
		}
		back, err := DecodeReply(to, out)
		if err != nil {
			t.Fatalf("%s→%s output does not collect: %v\n%s", from, to, err, preview(out))
		}
		if joinTextParts(reply.Parts) != "" && joinTextParts(back.Parts) == "" {
			t.Fatalf("%s→%s lost the text: %+v", from, to, back.Parts)
		}
		path := filepath.Join(convertedDir, fmt.Sprintf("%s_to_%s.txt", stem, to))
		if err := os.MkdirAll(convertedDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, out, 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("%s→%s: %d bytes -> %s", from, to, len(out), path)
	}
}
