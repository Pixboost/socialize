package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"google.golang.org/genai"
)

func TestCountSourcesSendsCorpusToVertex(t *testing.T) {
	var called bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		if r.Method != http.MethodPost || !strings.Contains(r.URL.Path, "test-model:countTokens") {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		var data struct {
			Contents []struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"contents"`
		}
		if err := json.NewDecoder(r.Body).Decode(&data); err != nil {
			t.Fatal(err)
		}
		if len(data.Contents) != 1 || len(data.Contents[0].Parts) != 1 || data.Contents[0].Parts[0].Text != "Source: https://example.com/\nText" {
			t.Errorf("unexpected count request: %+v", data)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"totalTokens":42}`))
	}))
	defer server.Close()
	client, err := genai.NewClient(context.Background(), &genai.ClientConfig{
		Backend: genai.BackendVertexAI, Project: "test-project", Location: "global",
		HTTPClient: server.Client(), HTTPOptions: genai.HTTPOptions{BaseURL: server.URL},
	})
	if err != nil {
		t.Fatal(err)
	}
	count, err := countSources(context.Background(), client, "test-model", "Source: https://example.com/\nText")
	if err != nil || count != 42 || !called {
		t.Fatalf("count=%d error=%v called=%v", count, err, called)
	}
}
