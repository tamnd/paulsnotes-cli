package paulsnotes

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/tamnd/any-cli/kit"
	"github.com/tamnd/any-cli/kit/errs"
)

// init registers the paulsnotes domain so kit and ant can discover it via a
// blank import.
func init() { kit.Register(Domain{}) }

// Domain is the paulsnotes URI driver.
type Domain struct{}

// Info describes the scheme, hostnames, and binary identity.
func (Domain) Info() kit.DomainInfo {
	return kit.DomainInfo{
		Scheme: "paulsnotes",
		Hosts:  []string{Host},
		Identity: kit.Identity{
			Binary: "paulsnotes",
			Short:  "Browse Paul's Online Math Notes from the command line.",
			Long: `paulsnotes reads the public HTML pages of Paul Dawkins' free math notes
at tutorial.math.lamar.edu and prints clean structured output.

No API key required. Five courses: Algebra, Calculus I–III, Differential Equations.`,
			Site: Host,
			Repo: "https://github.com/tamnd/paulsnotes-cli",
		},
	}
}

// Register installs the client factory and all operations onto app.
func (Domain) Register(app *kit.App) {
	app.SetClient(newClient)

	// courses: list the five courses (no HTTP request).
	kit.Handle(app, kit.OpMeta{
		Name:    "courses",
		Group:   "read",
		List:    true,
		Summary: "List all five math courses",
	}, listCourses)

	// sections: list sections for a given course slug.
	kit.Handle(app, kit.OpMeta{
		Name:    "sections",
		Group:   "read",
		List:    true,
		Summary: "List sections for a course (alg, calci, calcii, calciii, de)",
		Args:    []kit.Arg{{Name: "course", Help: "course slug (case-insensitive)"}},
	}, listSections)

	// export: dump all sections across all courses as JSONL.
	kit.Handle(app, kit.OpMeta{
		Name:    "export",
		Group:   "read",
		List:    true,
		Summary: "Export all sections across all courses as JSONL",
	}, exportSections)

	// info: aggregate statistics for the site.
	kit.Handle(app, kit.OpMeta{
		Name:    "info",
		Group:   "read",
		Single:  true,
		Summary: "Show site statistics (courses, total sections)",
	}, getSiteInfo)
}

// newClient builds a Client from kit.Config.
func newClient(_ context.Context, cfg kit.Config) (any, error) {
	c := DefaultConfig()
	if cfg.UserAgent != "" {
		c.UserAgent = cfg.UserAgent
	}
	if cfg.Rate > 0 {
		c.Rate = cfg.Rate
	}
	if cfg.Retries > 0 {
		c.Retries = cfg.Retries
	}
	if cfg.Timeout > 0 {
		c.Timeout = cfg.Timeout
	}
	return NewClient(c), nil
}

// --- inputs ---

type coursesInput struct {
	Limit  int     `kit:"flag,inherit" help:"max results"`
	Client *Client `kit:"inject"`
}

type sectionsInput struct {
	Course string  `kit:"arg" help:"course slug (alg, calci, calcii, calciii, de)"`
	Limit  int     `kit:"flag,inherit" help:"max results"`
	Client *Client `kit:"inject"`
}

type exportInput struct {
	Limit  int     `kit:"flag,inherit" help:"max results (0 = all)"`
	Client *Client `kit:"inject"`
}

type infoInput struct {
	Client *Client `kit:"inject"`
}

// --- handlers ---

func listCourses(_ context.Context, in coursesInput, emit func(*Course) error) error {
	courses := in.Client.Courses()
	for _, course := range courses {
		if in.Limit > 0 && course.Rank > in.Limit {
			break
		}
		if err := emit(course); err != nil {
			return err
		}
	}
	return nil
}

func listSections(ctx context.Context, in sectionsInput, emit func(*Section) error) error {
	sections, err := in.Client.Sections(ctx, in.Course)
	if err != nil {
		return mapErr(err)
	}
	for _, sec := range sections {
		if in.Limit > 0 && sec.Rank > in.Limit {
			break
		}
		if err := emit(sec); err != nil {
			return err
		}
	}
	return nil
}

func exportSections(ctx context.Context, in exportInput, emit func(*Section) error) error {
	all, err := in.Client.AllSections(ctx)
	if err != nil {
		return mapErr(err)
	}
	for _, sec := range all {
		if in.Limit > 0 && sec.Rank > in.Limit {
			break
		}
		if err := emit(sec); err != nil {
			return err
		}
	}
	return nil
}

func getSiteInfo(ctx context.Context, in infoInput, emit func(*SiteInfo) error) error {
	info, err := in.Client.Stats(ctx)
	if err != nil {
		return mapErr(err)
	}
	return emit(info)
}

// --- Resolver: URI driver string functions, network-free ---

// Classify turns a course slug or URL into (type, id).
func (Domain) Classify(input string) (uriType, id string, err error) {
	input = strings.TrimSpace(input)
	if u, parseErr := url.Parse(input); parseErr == nil &&
		(u.Scheme == "http" || u.Scheme == "https") {
		// Try to extract a course slug from a URL like
		// https://tutorial.math.lamar.edu/Classes/Alg/Alg.aspx
		parts := strings.Split(strings.Trim(u.Path, "/"), "/")
		if len(parts) >= 2 && strings.EqualFold(parts[0], "Classes") {
			return "course", parts[1], nil
		}
		return "", "", errs.Usage("unrecognized paulsnotes URL: %q", input)
	}
	slug, _ := canonicalize(input)
	if slug == "" {
		return "", "", errs.Usage("unrecognized paulsnotes reference: %q; valid: alg, calci, calcii, calciii, de", input)
	}
	return "course", slug, nil
}

// Locate returns the live https URL for a (type, id).
func (Domain) Locate(uriType, id string) (string, error) {
	if uriType != "course" {
		return "", errs.Usage("paulsnotes has no resource type %q", uriType)
	}
	slug, path := canonicalize(id)
	if slug == "" {
		return "", fmt.Errorf("unknown course %q", id)
	}
	return "https://" + Host + path, nil
}

func mapErr(err error) error {
	return err
}
