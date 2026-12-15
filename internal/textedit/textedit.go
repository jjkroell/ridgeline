// Package textedit lets members suggest wording changes to hand-written page
// text (the FAQ and Settings pages) without touching the page code.
//
// A page's paragraphs are its plain <p> elements (no attributes) whose content
// is only text and a few inline tags: <strong>/<b>, <em>/<i>, <code> and <a>.
// Such a paragraph is shown to the member in a tiny markup they can edit in a
// text box:
//
//	**bold**   _italic_   `code`   [link text](/address)
//
// and the edited markup is turned back into HTML for the page, keeping the
// paragraph's indentation, the file's line width and each link's original
// attributes. Paragraphs built by code ({expressions}, components, other
// tags) are not offered: the member is told to use Suggest a change instead.
package textedit

import (
	"fmt"
	"html"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Paragraph is one editable <p> in a source file.
type Paragraph struct {
	Section string // id of the enclosing <section id="…">, if any
	Heading string // that section's <h2>, as text
	Markup  string // the content as markup (see package doc)
	Plain   string // the content as the reader sees it, whitespace collapsed
	// Byte offsets of the content between <p> and </p> in the file.
	Start, End int
	open       map[string]string // link href → its original <a …> tag
}

var (
	paraRe    = regexp.MustCompile(`(?s)<p>(.*?)</p>`)
	sectionRe = regexp.MustCompile(`<section\s+id="([^"]+)"`)
	h2Re      = regexp.MustCompile(`(?s)<h2[^>]*>(.*?)</h2>`)
	tagRe     = regexp.MustCompile(`(?s)<[^>]*>`)
	hrefRe    = regexp.MustCompile(`\bhref="([^"]*)"`)
	classRe   = regexp.MustCompile(`\bclass="([^"]*)"`)
	wsRe      = regexp.MustCompile(`[ \t\r\n]+`)
)

// Paragraphs lists the file's editable paragraphs, in order.
func Paragraphs(src string) []Paragraph {
	type sec struct {
		at          int
		id, heading string
	}
	var secs []sec
	for _, m := range sectionRe.FindAllStringSubmatchIndex(src, -1) {
		s := sec{at: m[0], id: src[m[2]:m[3]]}
		if h := h2Re.FindStringSubmatch(src[m[1]:]); h != nil {
			s.heading = strings.TrimSpace(collapse(html.UnescapeString(tagRe.ReplaceAllString(h[1], ""))))
		}
		secs = append(secs, s)
	}
	var out []Paragraph
	for _, m := range paraRe.FindAllStringSubmatchIndex(src, -1) {
		inner := src[m[2]:m[3]]
		mk, plain, opens, ok := toMarkup(inner)
		if !ok || strings.TrimSpace(plain) == "" {
			continue
		}
		p := Paragraph{Markup: mk, Plain: plain, Start: m[2], End: m[3], open: opens}
		for _, s := range secs {
			if s.at < m[0] {
				p.Section, p.Heading = s.id, s.heading
			}
		}
		out = append(out, p)
	}
	return out
}

func collapse(s string) string { return wsRe.ReplaceAllString(s, " ") }

// Normalize is how plain text is compared: whitespace (no-break spaces
// included) collapsed to single spaces, trimmed.
func Normalize(s string) string {
	return strings.TrimSpace(collapse(strings.ReplaceAll(s, " ", " ")))
}

// toMarkup converts a paragraph's HTML to markup and to plain text. ok is
// false when it holds anything but text and the allowed inline tags.
func toMarkup(inner string) (markup, plain string, opens map[string]string, ok bool) {
	if strings.ContainsAny(inner, "{}") {
		return "", "", nil, false // Svelte expressions
	}
	opens = map[string]string{}
	var mk, pl strings.Builder
	var href string
	inLink := false
	rest := inner
	for rest != "" {
		i := strings.IndexByte(rest, '<')
		if i < 0 {
			i = len(rest)
		}
		if i > 0 {
			t := collapse(html.UnescapeString(rest[:i]))
			// Characters that mean something in the markup can't round-trip.
			if strings.ContainsAny(t, "*_`[]") {
				return "", "", nil, false
			}
			mk.WriteString(t)
			pl.WriteString(t)
			rest = rest[i:]
			continue
		}
		j := strings.IndexByte(rest, '>')
		if j < 0 {
			return "", "", nil, false
		}
		tag := rest[:j+1]
		rest = rest[j+1:]
		name := strings.ToLower(strings.Fields(strings.Trim(tag, "</>"))[0])
		closing := strings.HasPrefix(tag, "</")
		switch name {
		case "strong", "b":
			mk.WriteString("**")
		case "em", "i":
			mk.WriteString("_")
		case "code":
			mk.WriteString("`")
		case "a":
			if closing {
				if !inLink {
					return "", "", nil, false
				}
				mk.WriteString("](" + href + ")")
				inLink = false
			} else {
				m := hrefRe.FindStringSubmatch(tag)
				if m == nil || inLink {
					return "", "", nil, false
				}
				href = html.UnescapeString(m[1])
				opens[href] = tag
				mk.WriteString("[")
				inLink = true
			}
		default:
			return "", "", nil, false
		}
	}
	if inLink {
		return "", "", nil, false
	}
	return strings.TrimSpace(mk.String()), Normalize(pl.String()), opens, true
}

// Find returns the one paragraph whose plain text (as the reader saw it)
// matches; ok is false when none or several do.
func Find(src, plain string) (Paragraph, bool) {
	want := Normalize(plain)
	var hit []Paragraph
	for _, p := range Paragraphs(src) {
		if p.Plain == want {
			hit = append(hit, p)
		}
	}
	if len(hit) != 1 {
		return Paragraph{}, false
	}
	return hit[0], true
}

// FindMarkup returns the one paragraph whose markup is exactly markup.
func FindMarkup(src, markup string) (Paragraph, bool) {
	var hit []Paragraph
	for _, p := range Paragraphs(src) {
		if p.Markup == markup {
			hit = append(hit, p)
		}
	}
	if len(hit) != 1 {
		return Paragraph{}, false
	}
	return hit[0], true
}

// ErrMarkup explains why edited markup can't be used.
type ErrMarkup string

func (e ErrMarkup) Error() string { return string(e) }

// Check reports whether markup can be turned into HTML.
func Check(markup string) error {
	_, err := fromMarkup(markup, nil, "")
	return err
}

// Plain is the text a reader would see for markup (no marks, no addresses).
func Plain(markup string) string {
	var b strings.Builder
	toks, err := lex(markup)
	if err != nil {
		return Normalize(markup)
	}
	for _, t := range toks {
		if t.kind == tText || t.kind == tCode {
			b.WriteString(t.text)
		} else if t.kind == tLink {
			b.WriteString(t.text)
		}
	}
	return Normalize(b.String())
}

type tokKind int

const (
	tText tokKind = iota
	tBold
	tItalic
	tCode
	tLink
)

type tok struct {
	kind       tokKind
	text, href string
}

func isWord(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

// lex splits markup into text, bold/italic toggles, code spans and links.
func lex(s string) ([]tok, error) {
	var out []tok
	var text strings.Builder
	flush := func() {
		if text.Len() > 0 {
			out = append(out, tok{kind: tText, text: text.String()})
			text.Reset()
		}
	}
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		switch {
		case r == '*' && i+1 < len(rs) && rs[i+1] == '*':
			flush()
			out = append(out, tok{kind: tBold})
			i++
		case r == '*':
			return nil, ErrMarkup("a single * isn't allowed: use **two** for bold")
		case r == '_':
			// Only at a word's edge, so snake_case or an underscore inside a
			// word is rejected rather than silently italicised.
			prevWord := i > 0 && isWord(rs[i-1])
			nextWord := i+1 < len(rs) && isWord(rs[i+1])
			if prevWord && nextWord {
				return nil, ErrMarkup("_ is only for _italic_ text")
			}
			flush()
			out = append(out, tok{kind: tItalic})
		case r == '`':
			end := -1
			for j := i + 1; j < len(rs); j++ {
				if rs[j] == '`' {
					end = j
					break
				}
			}
			if end < 0 {
				return nil, ErrMarkup("a ` has no closing `")
			}
			flush()
			out = append(out, tok{kind: tCode, text: string(rs[i+1 : end])})
			i = end
		case r == '[':
			close := -1
			for j := i + 1; j < len(rs); j++ {
				if rs[j] == ']' {
					close = j
					break
				}
				if rs[j] == '[' {
					break
				}
			}
			if close < 0 || close+1 >= len(rs) || rs[close+1] != '(' {
				return nil, ErrMarkup("links are written [link text](/address)")
			}
			end := -1
			for j := close + 2; j < len(rs); j++ {
				if rs[j] == ')' {
					end = j
					break
				}
			}
			if end < 0 {
				return nil, ErrMarkup("a link's address has no closing )")
			}
			label := string(rs[i+1 : close])
			href := strings.TrimSpace(string(rs[close+2 : end]))
			if strings.ContainsAny(label, "*_`") {
				return nil, ErrMarkup("link text can't contain * _ or `")
			}
			if strings.TrimSpace(label) == "" {
				return nil, ErrMarkup("a link needs some text")
			}
			if !okHref(href) {
				return nil, ErrMarkup(fmt.Sprintf("%q isn't an address that can be linked: use /page, #section or https://…", href))
			}
			flush()
			out = append(out, tok{kind: tLink, text: label, href: href})
			i = end
		case r == ']':
			return nil, ErrMarkup("a ] has no matching [")
		default:
			text.WriteRune(r)
		}
	}
	flush()
	return out, nil
}

func okHref(h string) bool {
	if h == "" || strings.ContainsAny(h, " \"'<>\\{}`") {
		return false
	}
	switch {
	case strings.HasPrefix(h, "//"):
		return false
	case strings.HasPrefix(h, "/"), strings.HasPrefix(h, "#"):
		return true
	case strings.HasPrefix(h, "https://"), strings.HasPrefix(h, "http://"):
		return len(h) > 8
	}
	return false
}

// escape makes text safe as Svelte template text.
func escape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "{", "&#123;", "}", "&#125;", " ", "&nbsp;")
	return r.Replace(s)
}

// fromMarkup turns markup into one line of HTML. opens maps a link address
// to the <a …> tag it had before; a new link gets aClass (and, for another
// site, target="_blank" rel="noopener").
func fromMarkup(markup string, opens map[string]string, aClass string) (string, error) {
	if strings.ContainsAny(markup, "\r\n") {
		return "", ErrMarkup("keep it to one paragraph (no line breaks)")
	}
	if !utf8.ValidString(markup) || strings.ContainsRune(markup, 0) {
		return "", ErrMarkup("the text contains invalid characters")
	}
	toks, err := lex(markup)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	bold, ital := false, false
	for _, t := range toks {
		switch t.kind {
		case tText:
			b.WriteString(escape(t.text))
		case tBold:
			if bold {
				b.WriteString("</strong>")
			} else {
				b.WriteString("<strong>")
			}
			bold = !bold
		case tItalic:
			if ital {
				b.WriteString("</em>")
			} else {
				b.WriteString("<em>")
			}
			ital = !ital
		case tCode:
			b.WriteString("<code>" + escape(t.text) + "</code>")
		case tLink:
			open, ok := opens[t.href]
			if !ok {
				open = `<a href="` + html.EscapeString(t.href) + `"`
				if strings.HasPrefix(t.href, "http") {
					open += ` target="_blank" rel="noopener"`
				}
				if aClass != "" {
					open += ` class="` + aClass + `"`
				}
				open += ">"
			}
			b.WriteString(open + escape(t.text) + "</a>")
		}
	}
	if bold {
		return "", ErrMarkup("a ** has no closing **")
	}
	if ital {
		return "", ErrMarkup("an _ has no closing _")
	}
	return strings.TrimSpace(collapse(b.String())), nil
}

// linkClass is the class most links in the file use (so a new link looks
// like the others), or "" when they have none.
func linkClass(src string) string {
	count := map[string]int{}
	for _, a := range regexp.MustCompile(`<a\s[^>]*>`).FindAllString(src, -1) {
		c := ""
		if m := classRe.FindStringSubmatch(a); m != nil {
			c = m[1]
		}
		count[c]++
	}
	best, n := "", 0
	keys := make([]string, 0, len(count))
	for k := range count {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if count[k] > n {
			best, n = k, count[k]
		}
	}
	return best
}

// Width is the line width paragraphs are wrapped to (tabs count as 4).
const Width = 100

// Apply replaces paragraph p in src with newMarkup, wrapped like the original.
func Apply(src string, p Paragraph, newMarkup string) (string, error) {
	line, err := fromMarkup(newMarkup, p.open, linkClass(src))
	if err != nil {
		return "", err
	}
	orig := src[p.Start:p.End]
	var inner string
	if !strings.Contains(orig, "\n") {
		inner = line
	} else {
		// "\n<indent>text…\n<closing indent>": keep both indents.
		lines := strings.Split(orig, "\n")
		indent := ""
		for _, l := range lines[1:] {
			if strings.TrimSpace(l) != "" {
				indent = l[:len(l)-len(strings.TrimLeft(l, " \t"))]
				break
			}
		}
		closing := lines[len(lines)-1]
		if strings.TrimSpace(closing) != "" {
			closing = ""
		}
		inner = "\n" + strings.Join(wrap(line, indent), "\n") + "\n" + closing
	}
	return src[:p.Start] + inner + src[p.End:], nil
}

// wrap breaks one line of HTML at spaces outside tags, so no line passes
// Width (a single long word may).
func wrap(line, indent string) []string {
	var words []string
	var cur strings.Builder
	inTag := false
	for _, r := range line {
		switch {
		case r == '<':
			inTag = true
		case r == '>':
			inTag = false
		}
		if r == ' ' && !inTag {
			if cur.Len() > 0 {
				words = append(words, cur.String())
				cur.Reset()
			}
			continue
		}
		cur.WriteRune(r)
	}
	if cur.Len() > 0 {
		words = append(words, cur.String())
	}
	width := func(s string) int { return utf8.RuneCountInString(strings.ReplaceAll(s, "\t", "    ")) }
	var out []string
	l := indent
	for _, w := range words {
		if l != indent && width(l)+1+width(w) > Width {
			out = append(out, l)
			l = indent
		}
		if l != indent {
			l += " "
		}
		l += w
	}
	if l != indent {
		out = append(out, l)
	}
	return out
}
