package webcrawl

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCrawlDiscoversPagesRespectsRobotsAndRedirects(t *testing.T) {
	var blockedRequested bool
	var other *httptest.Server
	other = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("must not follow external URL")
	}))
	defer other.Close()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			fmt.Fprintln(w, "User-agent: *\nDisallow: /private")
		case "/":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprintf(w, `<html><head><title>Start</title></head><body><main><p>Home content</p>
			<a href="/article#first">article</a><a href="/article#second">again</a>
			<a href="/private">private</a><a href="/redirect">redirect</a>
			<a href="%s/">external</a></main></body></html>`, other.URL)
		case "/article":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<html><head><title>Article</title></head><body><main><p>Useful article text.</p></main></body></html>`)
		case "/redirect":
			http.Redirect(w, r, "/article", http.StatusFound)
		case "/private":
			blockedRequested = true
		default:
			http.NotFound(w, r)
		}
	}))
	defer s.Close()
	r := Crawl(context.Background(), []string{s.URL}, 20)
	if blockedRequested || len(r.Failures) != 0 || len(r.Pages) != 2 || r.Remaining != 0 {
		t.Fatalf("blocked=%v report=%+v", blockedRequested, r)
	}
	if !strings.Contains(strings.Join(r.Skipped, "\n"), "blocked by robots.txt") {
		t.Fatalf("missing robots report: %v", r.Skipped)
	}
	corpus := r.Corpus()
	if !strings.Contains(corpus, "Useful article text") || !strings.Contains(corpus, "Source: "+s.URL+"/article") {
		t.Fatalf("unexpected corpus: %s", corpus)
	}
}

func TestCrawlLimitsAndErrors(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			http.NotFound(w, r)
		case "/":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<html><body><main>Some content <a href="/missing">missing</a></main></body></html>`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer s.Close()
	limited := Crawl(context.Background(), []string{s.URL}, 1)
	if limited.Remaining != 1 || limited.Attempted != 1 || len(limited.Pages) != 1 {
		t.Fatalf("limited: %+v", limited)
	}
	failed := Crawl(context.Background(), []string{s.URL}, 10)
	if len(failed.Failures) != 1 || !strings.Contains(failed.Failures[0], "404") {
		t.Fatalf("failed: %+v", failed)
	}
}

func TestCrawlRejectsCrossOriginRedirect(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			http.NotFound(w, r)
			return
		}
		http.Redirect(w, r, "http://example.org/", http.StatusFound)
	}))
	defer s.Close()
	r := Crawl(context.Background(), []string{s.URL}, 10)
	if len(r.Failures) != 1 || !strings.Contains(r.Failures[0], "outside configured origins") {
		t.Fatalf("report: %+v", r)
	}
}
