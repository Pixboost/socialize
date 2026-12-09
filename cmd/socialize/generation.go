package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"google.golang.org/genai"
)

type generatedSeries struct {
	Posts []generatedPost `json:"posts"`
}

type generatedPost struct {
	Title   string   `json:"title"`
	Content string   `json:"content"`
	Sources []string `json:"sources"`
}

type contentGenerator interface {
	GenerateContent(context.Context, string, []*genai.Content, *genai.GenerateContentConfig) (*genai.GenerateContentResponse, error)
}

type vertexContentGenerator struct {
	client *genai.Client
}

func (g vertexContentGenerator) GenerateContent(ctx context.Context, model string, contents []*genai.Content, config *genai.GenerateContentConfig) (*genai.GenerateContentResponse, error) {
	return g.client.Models.GenerateContent(ctx, model, contents, config)
}

func generatePreview(ctx context.Context, cfg config, documents []sourceDocument, contextText string) (previewPlan, error) {
	client, err := genai.NewClient(ctx, &genai.ClientConfig{
		Backend:  genai.BackendVertexAI,
		Project:  cfg.Generation.Project,
		Location: cfg.Generation.Location,
	})
	if err != nil {
		return previewPlan{}, fmt.Errorf("configure Vertex AI: %w", err)
	}

	return generatePreviewWithGenerator(ctx, cfg, documents, contextText, vertexContentGenerator{client: client})
}

func generatePreviewWithGenerator(ctx context.Context, cfg config, documents []sourceDocument, contextText string, generator contentGenerator) (previewPlan, error) {
	prompt := buildGenerationPrompt(cfg, documents, contextText)
	response, err := generator.GenerateContent(ctx, cfg.Generation.Model, genai.Text(prompt), &genai.GenerateContentConfig{
		SystemInstruction: &genai.Content{Parts: []*genai.Part{{Text: cfg.Generation.Role}}},
		ResponseMIMEType:  "application/json",
		ResponseSchema:    generatedSeriesSchema(),
	})
	if err != nil {
		return previewPlan{}, fmt.Errorf("generate drafts with Vertex AI: %w", err)
	}
	var series generatedSeries
	if err := json.Unmarshal([]byte(response.Text()), &series); err != nil {
		return previewPlan{}, fmt.Errorf("decode generated drafts: %w", err)
	}
	if len(series.Posts) != cfg.DryRun.SampleSize {
		return previewPlan{}, fmt.Errorf("model returned %d posts; expected %d", len(series.Posts), cfg.DryRun.SampleSize)
	}

	knownSources := make(map[string]bool, len(documents))
	for _, document := range documents {
		knownSources[document.Reference] = true
	}
	posts := make([]previewPost, 0, len(series.Posts))
	for i, generated := range series.Posts {
		title := strings.TrimSpace(generated.Title)
		content := strings.TrimSpace(generated.Content)
		if title == "" || content == "" {
			return previewPlan{}, fmt.Errorf("model returned an empty title or content for post %d", i+1)
		}
		sources := cleanSources(generated.Sources, knownSources)
		if len(sources) == 0 {
			return previewPlan{}, fmt.Errorf("model returned no valid sources for post %d", i+1)
		}
		posts = append(posts, previewPost{
			ID:      stableID(cfg.Project, "linkedin", title, content, i),
			Channel: "linkedin",
			Status:  "draft",
			Content: content,
			Sources: sources,
		})
	}
	return previewPlan{Version: 1, Project: cfg.Project, Mode: "dry-run", Posts: posts}, nil
}

func buildGenerationPrompt(cfg config, documents []sourceDocument, contextText string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Create a connected series of exactly %d LinkedIn posts for the project %q.\n", cfg.DryRun.SampleSize, cfg.Project)
	fmt.Fprintf(&b, "Audience: %s\nTone: %s\n\n", cfg.Channels["linkedin"].Audience, cfg.Channels["linkedin"].Tone)
	b.WriteString("Use only claims supported by the source context below. Develop a coherent progression rather than repeating the same summary. Each post must stand alone, be useful to the audience, and be ready for human review. Return JSON matching the requested schema. Use source references exactly as they appear in the context; do not invent URLs.\n\n")
	b.WriteString("SOURCE CONTEXT:\n")
	b.WriteString(contextText)
	return b.String()
}

func cleanSources(sources []string, known map[string]bool) []string {
	result := make([]string, 0, len(sources))
	seen := make(map[string]bool)
	for _, source := range sources {
		source = strings.TrimSpace(source)
		if source != "" && known[source] && !seen[source] {
			seen[source] = true
			result = append(result, source)
		}
	}
	return result
}

func generatedSeriesSchema() *genai.Schema {
	return &genai.Schema{
		Type: genai.TypeObject,
		Properties: map[string]*genai.Schema{
			"posts": {
				Type: genai.TypeArray,
				Items: &genai.Schema{
					Type: genai.TypeObject,
					Properties: map[string]*genai.Schema{
						"title":   {Type: genai.TypeString},
						"content": {Type: genai.TypeString},
						"sources": {
							Type:  genai.TypeArray,
							Items: &genai.Schema{Type: genai.TypeString},
						},
					},
					Required: []string{"title", "content", "sources"},
				},
			},
		},
		Required: []string{"posts"},
	}
}
