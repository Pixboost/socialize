package main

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
	r := crawl(context.Background(), []string{s.URL}, 20)
	if blockedRequested || len(r.failures) != 0 || len(r.pages) != 2 || r.remaining != 0 {
		t.Fatalf("blocked=%v report=%+v", blockedRequested, r)
	}
	if !strings.Contains(strings.Join(r.skipped, "\n"), "blocked by robots.txt") {
		t.Fatalf("missing robots report: %v", r.skipped)
	}
	corpus := r.corpus()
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
	limited := crawl(context.Background(), []string{s.URL}, 1)
	if limited.remaining != 1 || limited.attempted != 1 || len(limited.pages) != 1 {
		t.Fatalf("limited: %+v", limited)
	}
	failed := crawl(context.Background(), []string{s.URL}, 10)
	if len(failed.failures) != 1 || !strings.Contains(failed.failures[0], "404") {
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
	r := crawl(context.Background(), []string{s.URL}, 10)
	if len(r.failures) != 1 || !strings.Contains(r.failures[0], "outside configured origins") {
		t.Fatalf("report: %+v", r)
	}
}
