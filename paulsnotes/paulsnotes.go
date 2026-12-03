// Package paulsnotes is the library behind the paulsnotes command line.
// It provides an HTTP client and typed record models for Paul's Online Math
// Notes at tutorial.math.lamar.edu.
package paulsnotes

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"golang.org/x/net/html"
)

// Course is one of the five math courses on Paul's Online Math Notes.
type Course struct {
	Rank  int    `json:"rank"  csv:"rank"  tsv:"rank"`
	Slug  string `json:"slug"  csv:"slug"  tsv:"slug"`
	Title string `json:"title" csv:"title" tsv:"title"`
	URL   string `json:"url"   csv:"url"   tsv:"url"`
}

// Section is one section (topic) within a course.
type Section struct {
	Rank   int    `json:"rank"   csv:"rank"   tsv:"rank"`
	Course string `json:"course" csv:"course" tsv:"course"`
	Number string `json:"number" csv:"number" tsv:"number"`
	Title  string `json:"title"  csv:"title"  tsv:"title"`
	URL    string `json:"url"    csv:"url"    tsv:"url"`
}

// DefaultUserAgent identifies the client to the site.
const DefaultUserAgent = "Mozilla/5.0 (compatible; paulsnotes-cli/dev; +https://github.com/tamnd/paulsnotes-cli)"

// Host is the hostname this client talks to.
const Host = "tutorial.math.lamar.edu"

// Config holds all tunable parameters for the Client.
type Config struct {
	BaseURL   string
	UserAgent string
	Rate      time.Duration
	Timeout   time.Duration
	Retries   int
}

// DefaultConfig returns a Config with polite defaults.
func DefaultConfig() Config {
	return Config{
		BaseURL:   "https://tutorial.math.lamar.edu",
		UserAgent: DefaultUserAgent,
		Rate:      300 * time.Millisecond,
		Timeout:   30 * time.Second,
		Retries:   3,
	}
}

// Client talks to tutorial.math.lamar.edu over HTTP.
// It is not safe for concurrent use across goroutines.
type Client struct {
	cfg  Config
	http *http.Client
	last time.Time
}

// NewClient returns a Client configured from cfg.
func NewClient(cfg Config) *Client {
	return &Client{
		cfg:  cfg,
		http: &http.Client{Timeout: cfg.Timeout},
	}
}

// knownCourses is the fixed five-course list. URLs are built at call time
// using c.cfg.BaseURL so tests can point at a local httptest server.
var knownCourseSlugs = []struct {
	Slug  string
	Title string
	Path  string
}{
	{"Alg", "Algebra", "/Classes/Alg/Alg.aspx"},
	{"CalcI", "Calculus I", "/Classes/CalcI/CalcI.aspx"},
	{"CalcII", "Calculus II", "/Classes/CalcII/CalcII.aspx"},
	{"CalcIII", "Calculus III", "/Classes/CalcIII/CalcIII.aspx"},
	{"DE", "Differential Equations", "/Classes/DE/DE.aspx"},
}

// Courses returns the hardcoded list of five courses. No HTTP request is made.
func (c *Client) Courses() []*Course {
	out := make([]*Course, len(knownCourseSlugs))
	for i, kc := range knownCourseSlugs {
		out[i] = &Course{
			Rank:  i + 1,
			Slug:  kc.Slug,
			Title: kc.Title,
			URL:   c.cfg.BaseURL + kc.Path,
		}
	}
	return out
}

// canonicalize looks up the canonical slug for a course name
// using case-insensitive matching. It returns "" if not found.
func canonicalize(course string) (string, string) {
	lower := strings.ToLower(course)
	for _, kc := range knownCourseSlugs {
		if strings.ToLower(kc.Slug) == lower {
			return kc.Slug, kc.Path
		}
	}
	return "", ""
}

// Sections fetches and parses all sections for the given course slug
// (case-insensitive). It returns an error if the slug is unrecognised.
func (c *Client) Sections(ctx context.Context, course string) ([]*Section, error) {
	slug, path := canonicalize(course)
	if slug == "" {
		return nil, fmt.Errorf("unknown course %q; valid: alg, calci, calcii, calciii, de", course)
	}
	url := c.cfg.BaseURL + path
	body, err := c.get(ctx, url)
	if err != nil {
		return nil, err
	}
	return parseSections(body, slug, c.cfg.BaseURL, path)
}

// sectionRE matches the number prefix at the start of a section title.
// Group 1 = number (digits, optional dot, optional digits).
// Group 2 = title remainder.
var sectionRE = regexp.MustCompile(`^(\d+\.?\d*)[.\s]+(.+)$`)

// parseSections extracts Section records from an HTML course index page.
func parseSections(body []byte, slug, baseURL, selfPath string) ([]*Section, error) {
	selfSuffix := strings.ToLower(selfPath)
	coursePrefix := strings.ToLower("/Classes/" + slug + "/")

	var sections []*Section
	rank := 1

	z := html.NewTokenizer(bytes.NewReader(body))
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			break
		}
		if tt != html.StartTagToken {
			continue
		}
		name, hasAttr := z.TagName()
		if string(name) != "a" || !hasAttr {
			continue
		}

		// Extract href attribute.
		var href string
		for {
			key, val, more := z.TagAttr()
			if string(key) == "href" {
				href = string(val)
			}
			if !more {
				break
			}
		}
		if href == "" {
			continue
		}
		// Must be a link within this course's Classes directory.
		hrefLower := strings.ToLower(href)
		if !strings.HasPrefix(hrefLower, coursePrefix) {
			continue
		}
		// Skip the self-link (the course index page itself).
		if strings.HasSuffix(hrefLower, selfSuffix) {
			continue
		}

		// Get the text content of this anchor.
		z.Next()
		text := strings.TrimSpace(string(z.Text()))
		if text == "" {
			continue
		}

		// Parse number and title from link text.
		m := sectionRE.FindStringSubmatch(text)
		if m == nil {
			continue
		}
		number := strings.TrimRight(m[1], ".")
		title := strings.TrimSpace(m[2])

		sections = append(sections, &Section{
			Rank:   rank,
			Course: slug,
			Number: number,
			Title:  title,
			URL:    baseURL + href,
		})
		rank++
	}
	return sections, nil
}

func (c *Client) get(ctx context.Context, url string) ([]byte, error) {
	var lastErr error
	for attempt := 0; attempt <= c.cfg.Retries; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(backoff(attempt)):
			}
		}
		body, retry, err := c.do(ctx, url)
		if err == nil {
			return body, nil
		}
		lastErr = err
		if !retry {
			return nil, err
		}
	}
	return nil, fmt.Errorf("get %s: %w", url, lastErr)
}

func (c *Client) do(ctx context.Context, url string) ([]byte, bool, error) {
	c.pace()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("User-Agent", c.cfg.UserAgent)

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, true, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
		return nil, true, fmt.Errorf("http %d", resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, false, fmt.Errorf("http %d", resp.StatusCode)
	}
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, true, err
	}
	return b, false, nil
}

func (c *Client) pace() {
	if c.cfg.Rate <= 0 {
		return
	}
	if wait := c.cfg.Rate - time.Since(c.last); wait > 0 {
		time.Sleep(wait)
	}
	c.last = time.Now()
}

func backoff(attempt int) time.Duration {
	return min(time.Duration(attempt)*500*time.Millisecond, 5*time.Second)
}

// SiteInfo holds aggregate statistics for the site.
type SiteInfo struct {
	TotalCourses  int    `json:"total_courses"`
	TotalSections int    `json:"total_sections"`
	Courses       string `json:"courses"`
	SiteURL       string `json:"site_url"`
}

// Stats fetches statistics by counting courses and sections.
func (c *Client) Stats(ctx context.Context) (*SiteInfo, error) {
	courses := c.Courses()
	total := 0
	names := make([]string, 0, len(courses))
	for _, cr := range courses {
		secs, err := c.Sections(ctx, cr.Slug)
		if err != nil {
			return nil, err
		}
		total += len(secs)
		names = append(names, cr.Title)
	}
	return &SiteInfo{
		TotalCourses:  len(courses),
		TotalSections: total,
		Courses:       strings.Join(names, ", "),
		SiteURL:       c.cfg.BaseURL,
	}, nil
}

// AllSections fetches sections across all five courses.
func (c *Client) AllSections(ctx context.Context) ([]*Section, error) {
	courses := c.Courses()
	var all []*Section
	for _, cr := range courses {
		secs, err := c.Sections(ctx, cr.Slug)
		if err != nil {
			return nil, err
		}
		all = append(all, secs...)
	}
	return all, nil
}
