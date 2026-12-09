package webcrawl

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

type Page struct {
	URL, Title, Text string
}

type page struct {
	url, title, text, method string
}

type Report struct {
	Pages                []Page
	Skipped, Failures    []string
	Attempted, Remaining int
}

func (r Report) Corpus() string {
	var b strings.Builder
	for _, p := range r.Pages {
		fmt.Fprintf(&b, "Source: %s\nTitle: %s\n\n%s\n\n", p.URL, p.Title, p.Text)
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

func Crawl(ctx context.Context, starts []string, maxPages int) Report {
	var report Report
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
			report.Failures = append(report.Failures, fmt.Sprintf("%s: %v", start, err))
			continue
		}
		u, err := normalize(base, start)
		if err != nil {
			report.Failures = append(report.Failures, fmt.Sprintf("%s: %v", start, err))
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
		report.Failures = append(report.Failures, "configure crawl rate: "+err.Error())
		return report
	}
	c.OnResponse(func(resp *colly.Response) {
		u := resp.Request.URL
		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			location := resp.Headers.Get("Location")
			if location == "" {
				report.Failures = append(report.Failures, fmt.Sprintf("%s: redirect has no Location", u))
				return
			}
			target, err := normalize(u, location)
			if err != nil || !allowed[target.Scheme+"://"+target.Host] {
				report.Failures = append(report.Failures, fmt.Sprintf("%s: redirect outside configured origins or invalid", u))
			} else {
				enqueue(target)
			}
			return
		}
		if resp.StatusCode != http.StatusOK {
			report.Failures = append(report.Failures, fmt.Sprintf("%s: HTTP %d", u, resp.StatusCode))
			return
		}
		if len(resp.Body) > maxBody {
			report.Failures = append(report.Failures, fmt.Sprintf("%s: page exceeds %d bytes", u, maxBody))
			return
		}
		contentType, _, _ := mime.ParseMediaType(resp.Headers.Get("Content-Type"))
		if contentType != "text/html" && contentType != "application/xhtml+xml" {
			report.Skipped = append(report.Skipped, fmt.Sprintf("%s: non-HTML content (%s)", u, contentType))
			return
		}
		doc, err := goquery.NewDocumentFromReader(bytes.NewReader(resp.Body))
		if err != nil {
			report.Failures = append(report.Failures, fmt.Sprintf("%s: parse HTML: %v", u, err))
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
			report.Failures = append(report.Failures, fmt.Sprintf("%s: %v", u, err))
			return
		}
		report.Pages = append(report.Pages, Page{URL: p.url, Title: p.title, Text: p.text})
		if p.method == "fallback" {
			report.Skipped = append(report.Skipped, fmt.Sprintf("%s: readability failed; used simplified body text", u))
		}
	})
	for len(queue) > 0 && report.Attempted < maxPages {
		if err := ctx.Err(); err != nil {
			report.Failures = append(report.Failures, err.Error())
			break
		}
		current := queue[0]
		queue = queue[1:]
		report.Attempted++
		err := c.Visit(current)
		if err != nil {
			if errors.Is(err, colly.ErrRobotsTxtBlocked) {
				report.Skipped = append(report.Skipped, current+": blocked by robots.txt")
			} else {
				report.Failures = append(report.Failures, fmt.Sprintf("%s: %v", current, err))
			}
		}
	}
	report.Remaining = len(queue)
	sort.Slice(report.Pages, func(i, j int) bool { return report.Pages[i].URL < report.Pages[j].URL })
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
