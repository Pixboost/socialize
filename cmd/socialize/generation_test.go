package main

import (
	"context"
	"strings"
	"testing"

	"google.golang.org/genai"
)

type fakeContentGenerator struct {
	prompt   string
	config   *genai.GenerateContentConfig
	response string
}

func (f *fakeContentGenerator) GenerateContent(_ context.Context, _ string, contents []*genai.Content, config *genai.GenerateContentConfig) (*genai.GenerateContentResponse, error) {
	f.prompt = contents[0].Parts[0].Text
	f.config = config
	response := f.response
	if response == "" {
		response = `{"posts":[{"title":"Speed matters","content":"Fast pages make the web easier to use.","sources":["https://example.com/speed"]},{"title":"Keep improving","content":"Measure the experience and improve it over time.","sources":["https://example.com/speed"]}]}`
	}
	return &genai.GenerateContentResponse{
		Candidates: []*genai.Candidate{{
			Content: &genai.Content{Parts: []*genai.Part{{
				Text: response,
			}}},
		}},
	}, nil
}

func TestGeneratePreviewUsesRoleAndValidatesSources(t *testing.T) {
	fake := &fakeContentGenerator{}
	cfg := config{
		Project: "Pixboost",
		Channels: map[string]channel{
			"linkedin": {Audience: "website teams", Tone: "helpful"},
		},
		DryRun: dryRunConfig{SampleSize: 2},
		Generation: generationConfig{
			Model: "test-model",
			Role:  "You are a marketing specialist.",
		},
	}
	documents := []sourceDocument{{Reference: "https://example.com/speed", Title: "Speed", Text: "Fast pages matter."}}
	plan, err := generatePreviewWithGenerator(context.Background(), cfg, documents, "Source: https://example.com/speed\nFast pages matter.", fake)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Posts) != 2 || plan.Posts[0].Status != "draft" || plan.Posts[0].Sources[0] != documents[0].Reference {
		t.Fatalf("plan = %+v", plan)
	}
	if !strings.Contains(fake.prompt, "Create a connected series of exactly 2") || !strings.Contains(fake.prompt, "Fast pages matter.") {
		t.Fatalf("prompt = %q", fake.prompt)
	}
	if fake.config.SystemInstruction == nil || fake.config.SystemInstruction.Parts[0].Text != cfg.Generation.Role {
		t.Fatalf("system instruction = %+v", fake.config.SystemInstruction)
	}
}

func TestGeneratePreviewRejectsUnknownSource(t *testing.T) {
	fake := &fakeContentGenerator{response: `{"posts":[{"title":"Unknown","content":"Unsupported claim.","sources":["https://example.com/unknown"]}]}`}
	cfg := config{
		Project:    "Pixboost",
		Channels:   map[string]channel{"linkedin": {}},
		DryRun:     dryRunConfig{SampleSize: 1},
		Generation: generationConfig{Model: "test-model", Role: "marketing specialist"},
	}
	_, err := generatePreviewWithGenerator(context.Background(), cfg, []sourceDocument{{Reference: "https://example.com/known"}}, "context", fake)
	if err == nil || !strings.Contains(err.Error(), "no valid sources") {
		t.Fatalf("error = %v", err)
	}
}
