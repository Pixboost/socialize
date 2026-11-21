package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	"google.golang.org/genai"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

func run() error {
	project := flag.String("project", "", "Google Cloud project ID")
	location := flag.String("location", "global", "Vertex AI location")
	model := flag.String("model", "", "Vertex AI model ID")
	window := flag.Int64("context-window", 0, "configured model context window in tokens")
	reserve := flag.Int64("reserve", 0, "tokens reserved for instructions and output")
	maxPages := flag.Int("max-pages", 500, "maximum URLs to request across both sites")
	output := flag.String("output", "website-corpus.txt", "new file for extracted text")
	crawlOnly := flag.Bool("crawl-only", false, "save corpus without calling Vertex AI")
	flag.Parse()
	if flag.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	if *maxPages <= 0 || *output == "" {
		return errors.New("max-pages must be positive and output must not be empty")
	}
	if !*crawlOnly && (*project == "" || *location == "" || *model == "" || *window <= 0 || *reserve <= 0 || *reserve >= *window) {
		return errors.New("set project, model, context-window, and a positive reserve smaller than the window (or use -crawl-only)")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	report := crawl(ctx, []string{"https://pixboost.com/", "https://help.pixboost.com/"}, *maxPages)
	corpus := report.corpus()
	fmt.Printf("Pages extracted: %d; URLs attempted: %d; skipped: %d; failures: %d; remaining: %d\n",
		len(report.pages), report.attempted, len(report.skipped), len(report.failures), report.remaining)
	for _, s := range report.skipped {
		fmt.Fprintf(os.Stderr, "Skipped: %s\n", s)
	}
	for _, s := range report.failures {
		fmt.Fprintf(os.Stderr, "Failure: %s\n", s)
	}
	if len(report.pages) == 0 {
		return errors.New("no pages extracted; no corpus was saved")
	}
	f, err := os.OpenFile(*output, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return fmt.Errorf("create corpus: %w", err)
	}
	if _, err := f.WriteString(corpus); err != nil {
		_ = f.Close()
		return fmt.Errorf("write corpus (file may be incomplete): %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close corpus: %w", err)
	}
	fmt.Printf("Corpus saved: %s (%d bytes)\n", *output, len(corpus))
	overBudget := false
	if !*crawlOnly {
		client, err := genai.NewClient(ctx, &genai.ClientConfig{Backend: genai.BackendVertexAI, Project: *project, Location: *location})
		if err != nil {
			return fmt.Errorf("configure Vertex AI: %w", err)
		}
		tokens, err := countSources(ctx, client, *model, corpus)
		if err != nil {
			return fmt.Errorf("count tokens with Vertex AI: %w", err)
		}
		fmt.Printf("Vertex AI model: %s; source tokens: %d; configured window: %d; reserve: %d; remaining after reserve: %d\n",
			*model, tokens, *window, *reserve, *window-*reserve-tokens)
		if tokens > *window-*reserve {
			fmt.Println("Result: source corpus exceeds the configured budget.")
			overBudget = true
		} else {
			fmt.Println("Result: source corpus fits the configured budget; this does not prove the full generation request or output will fit.")
		}
	}
	if len(report.failures) > 0 || report.remaining > 0 {
		return errors.New("crawl incomplete; results describe only extracted pages")
	}
	if overBudget {
		return errors.New("source corpus exceeds the configured budget")
	}
	return nil
}

func countSources(ctx context.Context, client *genai.Client, model, corpus string) (int64, error) {
	result, err := client.Models.CountTokens(ctx, model, genai.Text(corpus), nil)
	if err != nil {
		return 0, err
	}
	return int64(result.TotalTokens), nil
}
