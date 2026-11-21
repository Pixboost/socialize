package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	readability "codeberg.org/readeck/go-readability/v2"
	"github.com/PuerkitoBio/goquery"
	"github.com/gocolly/colly/v2"
)

const maxBody = 4 << 20

type page struct{ url, title, text, method string }
type crawlReport struct {
	pages                []page
	skipped, failures    []string
	attempted, remaining int
}

func (r crawlReport) corpus() string {
	var b strings.Builder
	for _, p := range r.pages {
		fmt.Fprintf(&b, "Source: %s\nTitle: %s\n\n%s\n\n", p.url, p.title, p.text)
	}
	return b.String()
}

func normalize(base *url.URL, raw string) (*url.URL, error) {
	u, err := base.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, errors.New("invalid HTTP URL")
	}
	u.Fragment = ""
	u.Host = strings.ToLower(u.Host)
	if u.Path == "" {
		u.Path = "/"
	}
	u.RawQuery = u.Query().Encode()
	return u, nil
}

func crawl(ctx context.Context, starts []string, maxPages int) crawlReport {
	var report crawlReport
	allowed := make(map[string]bool)
	var queue []string
	seen := make(map[string]bool)
	enqueue := func(u *url.URL) {
		s := u.String()
		if !seen[s] {
			seen[s] = true
			queue = append(queue, s)
		}
	}
	for _, start := range starts {
		base, err := url.Parse(start)
		if err != nil {
			report.failures = append(report.failures, fmt.Sprintf("%s: %v", start, err))
			continue
		}
		u, err := normalize(base, start)
		if err != nil {
			report.failures = append(report.failures, fmt.Sprintf("%s: %v", start, err))
			continue
		}
		allowed[u.Scheme+"://"+u.Host] = true
		enqueue(u)
	}
	c := colly.NewCollector(colly.UserAgent("SocializeWebsiteContext/0.1"), colly.MaxBodySize(maxBody+1))
	c.IgnoreRobotsTxt = false
	c.AllowURLRevisit = true
	c.ParseHTTPErrorResponse = true
	c.SetRequestTimeout(20 * time.Second)
	c.SetRedirectHandler(func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse })
	if err := c.Limit(&colly.LimitRule{DomainGlob: "*", Parallelism: 1, Delay: 150 * time.Millisecond}); err != nil {
		report.failures = append(report.failures, "configure crawl rate: "+err.Error())
		return report
	}
	c.OnResponse(func(resp *colly.Response) {
		u := resp.Request.URL
		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			location := resp.Headers.Get("Location")
			if location == "" {
				report.failures = append(report.failures, fmt.Sprintf("%s: redirect has no Location", u))
				return
			}
			target, err := normalize(u, location)
			if err != nil || !allowed[target.Scheme+"://"+target.Host] {
				report.failures = append(report.failures, fmt.Sprintf("%s: redirect outside configured origins or invalid", u))
			} else {
				enqueue(target)
			}
			return
		}
		if resp.StatusCode != http.StatusOK {
			report.failures = append(report.failures, fmt.Sprintf("%s: HTTP %d", u, resp.StatusCode))
			return
		}
		if len(resp.Body) > maxBody {
			report.failures = append(report.failures, fmt.Sprintf("%s: page exceeds %d bytes", u, maxBody))
			return
		}
		contentType, _, _ := mime.ParseMediaType(resp.Headers.Get("Content-Type"))
		if contentType != "text/html" && contentType != "application/xhtml+xml" {
			report.skipped = append(report.skipped, fmt.Sprintf("%s: non-HTML content (%s)", u, contentType))
			return
		}
		doc, err := goquery.NewDocumentFromReader(bytes.NewReader(resp.Body))
		if err != nil {
			report.failures = append(report.failures, fmt.Sprintf("%s: parse HTML: %v", u, err))
			return
		}
		doc.Find("a[href]").Each(func(_ int, s *goquery.Selection) {
			href, _ := s.Attr("href")
			target, err := normalize(u, href)
			if err == nil && allowed[target.Scheme+"://"+target.Host] {
				enqueue(target)
			}
		})
		p, err := extract(u, resp.Body, doc)
		if err != nil {
			report.failures = append(report.failures, fmt.Sprintf("%s: %v", u, err))
			return
		}
		report.pages = append(report.pages, p)
		if p.method == "fallback" {
			report.skipped = append(report.skipped, fmt.Sprintf("%s: readability failed; used simplified body text", u))
		}
	})
	for len(queue) > 0 && report.attempted < maxPages {
		if err := ctx.Err(); err != nil {
			report.failures = append(report.failures, err.Error())
			break
		}
		current := queue[0]
		queue = queue[1:]
		report.attempted++
		err := c.Visit(current)
		if err != nil {
			if errors.Is(err, colly.ErrRobotsTxtBlocked) {
				report.skipped = append(report.skipped, current+": blocked by robots.txt")
			} else {
				report.failures = append(report.failures, fmt.Sprintf("%s: %v", current, err))
			}
		}
	}
	report.remaining = len(queue)
	sort.Slice(report.pages, func(i, j int) bool { return report.pages[i].url < report.pages[j].url })
	return report
}

func extract(u *url.URL, body []byte, doc *goquery.Document) (page, error) {
	p := page{url: u.String(), method: "readability"}
	article, err := readability.FromReader(bytes.NewReader(body), u)
	if err == nil && article.Node != nil {
		var b strings.Builder
		if err := article.RenderText(&b); err != nil {
			return p, err
		}
		p.title = strings.TrimSpace(article.Title())
		p.text = strings.TrimSpace(b.String())
	}
	if p.text == "" {
		p.method = "fallback"
		p.title = strings.TrimSpace(doc.Find("title").First().Text())
		doc.Find("script, style, nav, footer, header, noscript, svg").Remove()
		selection := doc.Find("main").First()
		if selection.Length() == 0 {
			selection = doc.Find("body").First()
		}
		p.text = strings.Join(strings.Fields(selection.Text()), " ")
	}
	if p.text == "" {
		return p, errors.New("no readable text extracted (possibly JavaScript-rendered)")
	}
	return p, nil
}
