package main

import (
	"context"
	"crypto/sha1"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Pixboost/socialize/internal/webcrawl"
	"gopkg.in/yaml.v3"
)

type config struct {
	Project    string             `yaml:"project"`
	Sources    []sourceConfig     `yaml:"sources"`
	Channels   map[string]channel `yaml:"channels"`
	DryRun     dryRunConfig       `yaml:"dry_run"`
	Generation generationConfig   `yaml:"generation"`
}

type generationConfig struct {
	Project  string `yaml:"project"`
	Location string `yaml:"location"`
	Model    string `yaml:"model"`
	Role     string `yaml:"role"`
}

type sourceConfig struct {
	Type string   `yaml:"type"`
	Path string   `yaml:"path"`
	URLs []string `yaml:"urls"`
}

type channel struct {
	Audience string   `yaml:"audience"`
	Tone     string   `yaml:"tone"`
	Schedule schedule `yaml:"schedule"`
}

type schedule struct {
	Start    string   `yaml:"start"`
	Timezone string   `yaml:"timezone"`
	Days     []string `yaml:"days"`
	Time     string   `yaml:"time"`
	Weeks    int      `yaml:"weeks"`
}

type dryRunConfig struct {
	SampleSize    int    `yaml:"sample_size"`
	Output        string `yaml:"output"`
	ContextOutput string `yaml:"context_output"`
	MaxPages      int    `yaml:"max_pages"`
}

type sourceDocument struct {
	Reference string
	Title     string
	Text      string
}

type previewPlan struct {
	Version int           `yaml:"version"`
	Project string        `yaml:"project"`
	Mode    string        `yaml:"mode"`
	Posts   []previewPost `yaml:"posts"`
}

type previewPost struct {
	ID      string   `yaml:"id"`
	Channel string   `yaml:"channel"`
	Status  string   `yaml:"status"`
	Content string   `yaml:"content"`
	Sources []string `yaml:"sources"`
}

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

func run(args []string, out, errOut io.Writer) error {
	if len(args) == 0 || args[0] != "plan" {
		return errors.New("usage: socialize plan --config CONFIG [--dry-run] [--output FILE]")
	}

	fs := flag.NewFlagSet("plan", flag.ContinueOnError)
	fs.SetOutput(errOut)
	configPath := fs.String("config", "", "YAML configuration file")
	dryRun := fs.Bool("dry-run", false, "generate an isolated undated preview")
	output := fs.String("output", "", "preview output file (dry-run only)")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	if !*dryRun {
		return errors.New("only plan --dry-run is implemented; pass --dry-run")
	}
	if *configPath == "" {
		return errors.New("--config is required")
	}

	cfg, err := loadConfig(*configPath)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	fileDocuments, err := readSources(cfg.Sources, filepath.Dir(*configPath))
	if err != nil {
		return err
	}
	websiteDocuments, websiteContext, err := crawlSources(ctx, cfg.Sources, cfg.DryRun.MaxPages)
	if err != nil {
		return err
	}
	documents := append(fileDocuments, websiteDocuments...)
	if len(documents) == 0 {
		return errors.New("sources contained no readable text")
	}
	contextOutput := cfg.DryRun.ContextOutput
	if contextOutput == "" {
		contextOutput = "dry-run-context.txt"
	}
	contextText := docsContext(fileDocuments) + websiteContext
	if err := os.WriteFile(contextOutput, []byte(contextText), 0600); err != nil {
		return fmt.Errorf("write context %q: %w", contextOutput, err)
	}
	plan, err := buildPreview(ctx, cfg, documents, contextText)
	if err != nil {
		return err
	}
	outputPath := *output
	if outputPath == "" {
		outputPath = cfg.DryRun.Output
	}
	if outputPath == "" {
		outputPath = "dry-run-plan.yaml"
	}
	if err := writeNewYAML(outputPath, plan); err != nil {
		return err
	}
	fmt.Fprintf(out, "Context saved: %s\nDry-run preview saved: %s (%d posts)\n", contextOutput, outputPath, len(plan.Posts))
	return nil
}

func loadConfig(path string) (config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return config{}, fmt.Errorf("read config: %w", err)
	}
	var cfg config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return config{}, fmt.Errorf("parse config: %w", err)
	}
	if strings.TrimSpace(cfg.Project) == "" {
		return config{}, errors.New("config project must not be empty")
	}
	if len(cfg.Sources) == 0 {
		return config{}, errors.New("config must define at least one source")
	}
	if _, ok := cfg.Channels["linkedin"]; !ok {
		return config{}, errors.New("config must define a linkedin channel")
	}
	if cfg.DryRun.SampleSize == 0 {
		cfg.DryRun.SampleSize = 3
	}
	if cfg.DryRun.MaxPages == 0 {
		cfg.DryRun.MaxPages = 500
	}
	if cfg.DryRun.SampleSize < 1 {
		return config{}, errors.New("dry_run.sample_size must be positive")
	}
	if cfg.DryRun.MaxPages < 1 {
		return config{}, errors.New("dry_run.max_pages must be positive")
	}
	if cfg.Generation.Model != "" {
		if cfg.Generation.Project == "" {
			return config{}, errors.New("generation.project is required when generation.model is set")
		}
		if cfg.Generation.Location == "" {
			cfg.Generation.Location = "global"
		}
		if cfg.Generation.Role == "" {
			cfg.Generation.Role = "You are a marketing specialist creating accurate, useful LinkedIn content."
		}
	}
	for i, source := range cfg.Sources {
		switch source.Type {
		case "files":
			if strings.TrimSpace(source.Path) == "" {
				return config{}, fmt.Errorf("sources[%d].path must not be empty", i)
			}
		case "websites":
			if len(source.URLs) == 0 {
				return config{}, fmt.Errorf("sources[%d].urls must not be empty", i)
			}
		default:
			return config{}, fmt.Errorf("sources[%d].type %q is unsupported; use files or websites", i, source.Type)
		}
	}
	return cfg, nil
}

func buildPreview(ctx context.Context, cfg config, documents []sourceDocument, contextText string) (previewPlan, error) {
	if len(documents) == 0 {
		return previewPlan{}, errors.New("sources contained no readable text")
	}
	if cfg.Generation.Model != "" {
		return generatePreview(ctx, cfg, documents, contextText)
	}
	channel := cfg.Channels["linkedin"]
	posts := make([]previewPost, 0, cfg.DryRun.SampleSize)
	for i := 0; i < cfg.DryRun.SampleSize; i++ {
		doc := documents[i%len(documents)]
		excerpt := firstParagraph(doc.Text)
		if excerpt == "" {
			continue
		}
		title := doc.Title
		if title == "" {
			title = filepath.Base(doc.Reference)
		}
		content := draftContent(title, excerpt, channel)
		posts = append(posts, previewPost{
			ID:      stableID(cfg.Project, "linkedin", title, excerpt, i),
			Channel: "linkedin",
			Status:  "draft",
			Content: content,
			Sources: []string{doc.Reference},
		})
	}
	if len(posts) == 0 {
		return previewPlan{}, errors.New("sources contained no non-empty paragraphs")
	}
	return previewPlan{Version: 1, Project: cfg.Project, Mode: "dry-run", Posts: posts}, nil
}

func readSources(sources []sourceConfig, configDir string) ([]sourceDocument, error) {
	var paths []string
	for _, source := range sources {
		if source.Type != "files" {
			continue
		}
		path := source.Path
		if !filepath.IsAbs(path) {
			path = filepath.Join(configDir, path)
		}
		info, err := os.Stat(path)
		if err != nil {
			return nil, fmt.Errorf("read source %q: %w", source.Path, err)
		}
		if info.IsDir() {
			err := filepath.Walk(path, func(current string, info os.FileInfo, err error) error {
				if err != nil {
					return err
				}
				if !info.IsDir() {
					paths = append(paths, current)
				}
				return nil
			})
			if err != nil {
				return nil, fmt.Errorf("walk source %q: %w", source.Path, err)
			}
		} else {
			paths = append(paths, path)
		}
	}
	sort.Strings(paths)
	documents := make([]sourceDocument, 0, len(paths))
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read source %q: %w", path, err)
		}
		text := strings.TrimSpace(string(data))
		if text == "" {
			continue
		}
		documents = append(documents, sourceDocument{
			Reference: documentReference(text, path),
			Title:     documentTitle(text),
			Text:      text,
		})
	}
	return documents, nil
}

func crawlSources(ctx context.Context, sources []sourceConfig, maxPages int) ([]sourceDocument, string, error) {
	var documents []sourceDocument
	var context strings.Builder
	for _, source := range sources {
		if source.Type != "websites" {
			continue
		}
		report := webcrawl.Crawl(ctx, source.URLs, maxPages)
		if len(report.Pages) == 0 {
			return nil, "", fmt.Errorf("website crawl produced no readable pages: %s", strings.Join(report.Failures, "; "))
		}
		if len(report.Failures) > 0 || report.Remaining > 0 {
			return nil, "", fmt.Errorf("website crawl incomplete: %d failures, %d URLs remaining", len(report.Failures), report.Remaining)
		}
		context.WriteString(report.Corpus())
		for _, page := range report.Pages {
			documents = append(documents, sourceDocument{
				Reference: page.URL,
				Title:     page.Title,
				Text:      page.Text,
			})
		}
	}
	return documents, context.String(), nil
}

func docsContext(documents []sourceDocument) string {
	var b strings.Builder
	for _, doc := range documents {
		fmt.Fprintf(&b, "Source: %s\nTitle: %s\n\n%s\n\n", doc.Reference, doc.Title, doc.Text)
	}
	return b.String()
}

func documentTitle(text string) string {
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "Title: ") {
			return strings.TrimSpace(strings.TrimPrefix(line, "Title: "))
		}
	}
	return ""
}

func documentReference(text, fallback string) string {
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "Source: ") {
			reference := strings.TrimSpace(strings.TrimPrefix(line, "Source: "))
			if reference != "" {
				return reference
			}
		}
	}
	return fallback
}

func firstParagraph(text string) string {
	paragraphs := strings.FieldsFunc(text, func(r rune) bool { return r == '\n' })
	for _, paragraph := range paragraphs {
		paragraph = strings.TrimSpace(paragraph)
		if paragraph != "" && !strings.HasPrefix(paragraph, "Source: ") && !strings.HasPrefix(paragraph, "Title: ") {
			return paragraph
		}
	}
	return ""
}

func draftContent(title, excerpt string, channel channel) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n\n", title)
	b.WriteString(excerpt)
	if channel.Audience != "" {
		fmt.Fprintf(&b, "\n\nFor %s, this is a useful reminder to look beyond the feature and consider the experience it creates.", channel.Audience)
	}
	if channel.Tone != "" {
		fmt.Fprintf(&b, "\n\nTone for review: %s.", channel.Tone)
	}
	return b.String()
}

func stableID(project, channel, title, excerpt string, index int) string {
	sum := sha1.Sum([]byte(fmt.Sprintf("%s|%s|%s|%s|%d", project, channel, title, excerpt, index)))
	return fmt.Sprintf("%s-%02d-%x", slug(title), index+1, sum[:4])
}

func slug(value string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(value) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		} else if b.Len() > 0 {
			b.WriteByte('-')
		}
	}
	result := strings.Trim(b.String(), "-")
	if result == "" {
		return "post"
	}
	return result
}

func writeNewYAML(path string, value any) error {
	if path == "" {
		return errors.New("output path must not be empty")
	}
	data, err := yaml.Marshal(value)
	if err != nil {
		return fmt.Errorf("encode preview: %w", err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		return fmt.Errorf("write preview %q: %w", path, err)
	}
	return nil
}
