package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestDryRunWritesUndatedIsolatedPreview(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "source.txt")
	config := filepath.Join(dir, "config.yaml")
	output := filepath.Join(dir, "preview.yaml")
	if err := os.WriteFile(source, []byte("Source: https://example.com/article\nTitle: Faster websites\n\nA faster website gives people a better experience."), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, []byte(`
project: Pixboost
sources:
  - type: files
    path: source.txt
channels:
  linkedin:
    audience: people building websites
    tone: helpful
dry_run:
  sample_size: 2
  context_output: CONTEXT_OUTPUT
`), 0600); err != nil {
		t.Fatal(err)
	}
	configData, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, []byte(strings.ReplaceAll(string(configData), "CONTEXT_OUTPUT", filepath.Join(dir, "context.txt"))), 0600); err != nil {
		t.Fatal(err)
	}

	var out strings.Builder
	if err := run([]string{"plan", "--config", config, "--dry-run", "--output", output}, &out, &out); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	var plan previewPlan
	if err := yaml.Unmarshal(data, &plan); err != nil {
		t.Fatal(err)
	}
	if plan.Mode != "dry-run" || plan.Project != "Pixboost" || len(plan.Posts) != 2 {
		t.Fatalf("unexpected plan: %+v", plan)
	}
	for _, post := range plan.Posts {
		if post.Status != "draft" || post.Channel != "linkedin" || len(post.Sources) != 1 {
			t.Fatalf("unexpected post: %+v", post)
		}
		if post.Sources[0] != "https://example.com/article" {
			t.Fatalf("source = %q", post.Sources[0])
		}
		if strings.Contains(string(data), "publish_date") {
			t.Fatalf("dry-run must not schedule posts: %s", data)
		}
	}
	if !strings.Contains(out.String(), "Dry-run preview saved") {
		t.Fatalf("output = %q", out.String())
	}
}

func TestPlanRequiresDryRun(t *testing.T) {
	var output strings.Builder
	if err := run([]string{"plan", "--config", "config.yaml"}, &output, &output); err == nil {
		t.Fatal("expected dry-run requirement")
	}
}

func TestCrawlSourcesProducesContextDocuments(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<html><head><title>Website speed</title></head><body><main><p>Fast pages help people.</p></main></body></html>`)
	}))
	defer server.Close()

	documents, contextText, err := crawlSources(context.Background(), []sourceConfig{{Type: "websites", URLs: []string{server.URL}}}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(documents) != 1 || documents[0].Reference != server.URL+"/" {
		t.Fatalf("documents = %+v", documents)
	}
	if !strings.Contains(contextText, "Fast pages help people.") || !strings.Contains(contextText, "Source: "+server.URL+"/") {
		t.Fatalf("context = %q", contextText)
	}
}
