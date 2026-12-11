package community

import (
	"bytes"
	"regexp"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/util"
)

// Markdown is rendered on the server and the page inserts the result as HTML,
// so this renderer is the XSS boundary. What keeps it safe:
//   - raw HTML in the source is never passed through (goldmark escapes it
//     unless html.WithUnsafe, which is NOT set);
//   - goldmark drops javascript:/vbscript:/data: link targets (IsDangerousURL);
//   - images are rendered as plain links, so a post can't make every reader's
//     browser fetch a third-party URL (tracking pixels, hot-linking).
//
// Tests in markdown_test.go pin these.
var md = goldmark.New(
	goldmark.WithExtensions(extension.GFM), // tables, strikethrough, autolinks, task lists
	goldmark.WithParserOptions(parser.WithAutoHeadingID()),
	goldmark.WithRendererOptions(
		html.WithHardWraps(),
		renderer.WithNodeRenderers(util.Prioritized(imageAsLink{}, 100)),
	),
)

// imageAsLink renders ![alt](url) as <a href="url">alt</a>.
type imageAsLink struct{}

func (imageAsLink) RegisterFuncs(reg renderer.NodeRendererFuncRegisterer) {
	reg.Register(ast.KindImage, func(w util.BufWriter, src []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		img := n.(*ast.Image)
		alt := nodeText(img, src)
		if len(alt) == 0 {
			alt = img.Destination
		}
		if html.IsDangerousURL(img.Destination) {
			_, _ = w.Write(util.EscapeHTML(alt))
			return ast.WalkSkipChildren, nil
		}
		_, _ = w.WriteString(`<a href="`)
		_, _ = w.Write(util.EscapeHTML(util.URLEscape(img.Destination, true)))
		_, _ = w.WriteString(`">`)
		_, _ = w.Write(util.EscapeHTML(alt))
		_, _ = w.WriteString(`</a>`)
		return ast.WalkSkipChildren, nil
	})
}

func nodeText(n ast.Node, src []byte) []byte {
	var b bytes.Buffer
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		if t, ok := c.(*ast.Text); ok {
			b.Write(t.Segment.Value(src))
		} else {
			b.Write(nodeText(c, src))
		}
	}
	return b.Bytes()
}

var (
	// [[node:ABCD1234]] — a node by public-key prefix (2+ hex digits). Spaces
	// around the key are allowed ("[[node: ABCD]]" is an easy typo to make).
	nodeRef = regexp.MustCompile(`\[\[\s*node\s*:\s*([0-9A-Fa-f]{2,64})\s*\]\]`)
	// [[Page title]] or [[page-slug|shown text]] — a wiki link.
	wikiRef = regexp.MustCompile(`\[\[([^\[\]|:]{1,100})(?:\|([^\[\]]{1,100}))?\]\]`)
	// External links get rel="nofollow ugc noopener" (user content).
	extLink = regexp.MustCompile(`<a href="(https?:)`)
)

// expandRefs turns Ridgeline's [[…]] shorthand into ordinary Markdown links,
// leaving fenced and inline code untouched. The node page resolves a prefix
// itself; the client upgrades these links to show the node's name.
func expandRefs(src string) string {
	lines := strings.Split(src, "\n")
	fence := false
	for i, line := range lines {
		if t := strings.TrimSpace(line); strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			fence = !fence
			continue
		}
		if fence {
			continue
		}
		// Split on backticks: odd segments are inline code.
		parts := strings.Split(line, "`")
		for j := 0; j < len(parts); j += 2 {
			p := nodeRef.ReplaceAllStringFunc(parts[j], func(m string) string {
				k := strings.ToUpper(nodeRef.FindStringSubmatch(m)[1])
				return "[" + k + "](/nodes/" + k + ")"
			})
			p = wikiRef.ReplaceAllStringFunc(p, func(m string) string {
				sm := wikiRef.FindStringSubmatch(m)
				target, text := strings.TrimSpace(sm[1]), strings.TrimSpace(sm[2])
				if text == "" {
					text = target
				}
				slug := Slugify(target)
				if slug == "" {
					return m
				}
				return "[" + escapeLinkText(text) + "](/wiki/" + slug + ")"
			})
			parts[j] = p
		}
		lines[i] = strings.Join(parts, "`")
	}
	return strings.Join(lines, "\n")
}

func escapeLinkText(s string) string {
	return strings.NewReplacer(`[`, `\[`, `]`, `\]`).Replace(s)
}

// Render turns user Markdown into safe HTML.
func Render(src string) string {
	var b bytes.Buffer
	if err := md.Convert([]byte(expandRefs(src)), &b); err != nil {
		return "<p>" + string(util.EscapeHTML([]byte(src))) + "</p>"
	}
	return extLink.ReplaceAllString(b.String(), `<a rel="nofollow ugc noopener" target="_blank" href="$1`)
}

var slugStrip = regexp.MustCompile(`[^a-z0-9]+`)

// Slugify makes a page slug from a title: lower-case words joined by hyphens.
func Slugify(title string) string {
	s := slugStrip.ReplaceAllString(strings.ToLower(title), "-")
	s = strings.Trim(s, "-")
	if len(s) > 80 {
		s = strings.TrimRight(s[:80], "-")
	}
	return s
}

// ValidSlug reports whether s is already a clean slug.
func ValidSlug(s string) bool { return s != "" && Slugify(s) == s }

// CountExternalLinks counts the off-site links a post would render (links and
// bare URLs alike), for the new-account link rule. Links to node and wiki
// pages don't count.
func CountExternalLinks(src string) int {
	return strings.Count(Render(src), `<a rel="nofollow`)
}
