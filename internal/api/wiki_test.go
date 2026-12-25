package api

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
	"unicode"

	"github.com/langerma/dumpstore/internal/apispec"
)

// wiki/API-Reference.md is hand-written behaviour notes, one "### METHOD
// /path" section per route. TestWikiAPIReference keeps it in step with the
// route registry (#319): every route has a section, every section is a
// route, and the endpoint index between the markers is generated (`make
// openapi`, like api/openapi.json).

const wikiAPIFile = "../../wiki/API-Reference.md"

const (
	wikiIndexBegin = "<!-- BEGIN GENERATED endpoint index: make openapi -->"
	wikiIndexEnd   = "<!-- END GENERATED -->"
)

// reWikiRoute matches a route section heading. A heading may list sibling
// routes as " · /suffix", each replacing the path's last segment
// ("### POST /api/v1/pools/{pool}/cache · /log · /spare").
var reWikiRoute = regexp.MustCompile(`^### (GET|POST|PUT|PATCH|DELETE) (/\S*)((?: · /\S+)*)$`)

// reWikiRouteLike matches any heading that starts like a route section.
var reWikiRouteLike = regexp.MustCompile(`^### (GET|POST|PUT|PATCH|DELETE) `)

// wikiSections maps "METHOD /path" to the anchor of the section that
// documents it, and reports headings that look like a route but don't
// follow the pattern.
func wikiSections(md string) (anchors map[string]string, malformed []string) {
	anchors = map[string]string{}
	seen := map[string]int{}
	for line := range strings.SplitSeq(md, "\n") {
		if !strings.HasPrefix(line, "#") {
			continue
		}
		text := strings.TrimSpace(strings.TrimLeft(line, "#"))
		anchor := githubSlug(text)
		if n := seen[anchor]; n > 0 {
			seen[anchor] = n + 1
			anchor = fmt.Sprintf("%s-%d", anchor, n)
		} else {
			seen[anchor] = 1
		}
		m := reWikiRoute.FindStringSubmatch(line)
		if m == nil {
			if reWikiRouteLike.MatchString(line) {
				malformed = append(malformed, line)
			}
			continue
		}
		method, path := m[1], m[2]
		anchors[method+" "+path] = anchor
		base := path[:strings.LastIndex(path, "/")]
		for _, suffix := range strings.Split(m[3], " · ")[1:] {
			anchors[method+" "+base+suffix] = anchor
		}
	}
	return anchors, malformed
}

// githubSlug is GitHub's heading anchor: lowercase, everything but letters,
// digits, spaces, '-' and '_' dropped, spaces turned into '-'. Duplicates
// get -1, -2, … (wikiSections).
func githubSlug(heading string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(heading) {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_':
			b.WriteRune(r)
		case r == ' ':
			b.WriteByte('-')
		}
	}
	return b.String()
}

// wikiIndex renders the endpoint index: one table per top-level SDK group,
// groups and routes in registry order, each path linked to its section.
func wikiIndex(t *testing.T, anchors map[string]string) string {
	var order []string
	byGroup := map[string][]apispec.Route{}
	for _, r := range fullRegistry(t).Routes() {
		top, _, _ := strings.Cut(r.Group, ".")
		if _, ok := byGroup[top]; !ok {
			order = append(order, top)
		}
		byGroup[top] = append(byGroup[top], r)
	}
	var b strings.Builder
	b.WriteString(wikiIndexBegin + "\n\n")
	b.WriteString("Generated from the route registry by `make openapi`; don't edit by hand. Each path links to its section below.\n")
	for _, group := range order {
		fmt.Fprintf(&b, "\n**%s**\n\n| Method | Path | Summary |\n|---|---|---|\n", group)
		for _, r := range byGroup[group] {
			key := r.Method + " " + r.Path
			fmt.Fprintf(&b, "| `%s` | [`%s`](#%s) | %s |\n", r.Method, r.Path, anchors[key], strings.ReplaceAll(r.Summary, "|", `\|`))
		}
	}
	b.WriteString("\n" + wikiIndexEnd)
	return b.String()
}

func TestWikiAPIReference(t *testing.T) {
	raw, err := os.ReadFile(wikiAPIFile)
	if err != nil {
		t.Fatal(err)
	}
	md := string(raw)

	anchors, malformed := wikiSections(md)
	for _, h := range malformed {
		t.Errorf("wiki/API-Reference.md: route heading %q doesn't match \"### METHOD /path\" (siblings as \" · /suffix\")", h)
	}
	routes := map[string]bool{}
	for _, r := range fullRegistry(t).Routes() {
		key := r.Method + " " + r.Path
		routes[key] = true
		if _, ok := anchors[key]; !ok {
			t.Errorf("wiki/API-Reference.md has no section for %s — add \"### %s\" with its behaviour notes", key, key)
		}
	}
	for key := range anchors {
		if !routes[key] {
			t.Errorf("wiki/API-Reference.md documents %s, which is not a registered route — remove or rename the section", key)
		}
	}
	if t.Failed() {
		return
	}

	begin := strings.Index(md, wikiIndexBegin)
	end := strings.Index(md, wikiIndexEnd)
	if begin < 0 || end < begin {
		t.Fatalf("wiki/API-Reference.md: endpoint index markers missing (%q … %q)", wikiIndexBegin, wikiIndexEnd)
	}
	want := wikiIndex(t, anchors)
	got := md[begin : end+len(wikiIndexEnd)]
	if got == want {
		return
	}
	if *update {
		out := md[:begin] + want + md[end+len(wikiIndexEnd):]
		if err := os.WriteFile(wikiAPIFile, []byte(out), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	t.Fatal("wiki/API-Reference.md: the endpoint index is stale — run `make openapi` and commit the result")
}

// TestGithubSlug pins the anchor rule against headings the page uses.
func TestGithubSlug(t *testing.T) {
	for heading, want := range map[string]string{
		"GET /api/v1/datasets/{name}/properties":          "get-apiv1datasetsnameproperties",
		"POST /api/v1/pools/{pool}/cache · /log · /spare": "post-apiv1poolspoolcache--log--spare",
		"Reference guard (409)":                           "reference-guard-409",
		"PUT /api/v1/smb/timemachine/{name}":              "put-apiv1smbtimemachinename",
		"GET /api/v1/auto-snapshot/schedules":             "get-apiv1auto-snapshotschedules",
	} {
		if got := githubSlug(heading); got != want {
			t.Errorf("githubSlug(%q) = %q, want %q", heading, got, want)
		}
	}
	// A repeated heading text gets a numbered anchor, as on GitHub.
	anchors, _ := wikiSections("## GET /a\n### GET /a\n### GET /b\n")
	if anchors["GET /a"] != "get-a-1" || anchors["GET /b"] != "get-b" {
		t.Errorf("anchors = %v, want GET /a → get-a-1, GET /b → get-b", anchors)
	}
}
