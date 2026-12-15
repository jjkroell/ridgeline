package textedit

import (
	"os"
	"strings"
	"testing"
)

func pages(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, p := range []string{"../../web/src/routes/faq/+page.svelte", "../../web/src/routes/settings/+page.svelte"} {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		out[p] = string(b)
	}
	return out
}

// Every editable paragraph of the real pages survives a no-change round trip:
// same markup back, and the rest of the file untouched.
func TestRealPagesRoundTrip(t *testing.T) {
	for name, src := range pages(t) {
		ps := Paragraphs(src)
		if len(ps) < 10 {
			t.Fatalf("%s: only %d editable paragraphs", name, len(ps))
		}
		for _, p := range ps {
			out, err := Apply(src, p, p.Markup)
			if err != nil {
				t.Fatalf("%s %q: %v", name, p.Markup, err)
			}
			if out[:p.Start] != src[:p.Start] {
				t.Fatal("text before the paragraph changed")
			}
			q, ok := FindMarkup(out, p.Markup)
			if !ok || q.Plain != p.Plain {
				t.Fatalf("%s: round trip lost %q", name, p.Markup)
			}
			if _, ok := Find(src, p.Plain); !ok {
				// Duplicate paragraphs can't be targeted; there should be none.
				t.Errorf("%s: paragraph not uniquely findable: %q", name, p.Plain)
			}
		}
		t.Logf("%s: %d editable paragraphs", name, len(ps))
	}
}

func TestMarkupOfRealParagraph(t *testing.T) {
	src := pages(t)["../../web/src/routes/settings/+page.svelte"]
	p, ok := Find(src, "Companions: in the MeshCore app, open the radio settings, choose the USA/Canada preset, then change the frequency to 909.000. The preset then shows as Custom, which is expected.")
	if !ok {
		t.Fatal("not found")
	}
	want := "**Companions:** in the MeshCore app, open the radio settings, choose the _USA/Canada_ preset, then change the frequency to 909.000. The preset then shows as _Custom_, which is expected."
	if p.Markup != want {
		t.Fatalf("markup = %q", p.Markup)
	}
	if p.Section == "" {
		t.Fatal("no section")
	}
}

func TestApplyEditKeepsLinksAndWraps(t *testing.T) {
	src := "<section id=\"s\">\n\t<h2>Head</h2>\n\t<p>\n\t\tRead <a href=\"/faq#retune\" class=\"x\">how to retune</a> first.\n\t</p>\n</section>\n"
	p, ok := Find(src, "Read how to retune first.")
	if !ok || p.Markup != "Read [how to retune](/faq#retune) first." || p.Heading != "Head" {
		t.Fatalf("p = %+v", p)
	}
	long := "Please **always** read [how to retune](/faq#retune) and [the guide](https://example.org/g) before you change anything at all on a remote repeater you can't reach {easily} & safely."
	out, err := Apply(src, p, long)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{
		`<a href="/faq#retune" class="x">how to retune</a>`,                                      // original tag kept
		`<a href="https://example.org/g" target="_blank" rel="noopener" class="x">the guide</a>`, // new link styled like the file's
		"<strong>always</strong>", "&#123;easily&#125;", "&amp; safely.",
		"\t<p>\n\t\tPlease", "\n\t</p>\n</section>",
	} {
		if !strings.Contains(out, w) {
			t.Fatalf("missing %q in\n%s", w, out)
		}
	}
	for _, l := range strings.Split(out, "\n") {
		if n := len(strings.ReplaceAll(l, "\t", "    ")); n > Width+20 {
			t.Fatalf("line too long (%d): %q", n, l)
		}
	}
	if q, ok := FindMarkup(out, long); !ok || q.Plain != Plain(long) {
		t.Fatalf("edited paragraph not found again: %+v", q)
	}
}

func TestBadMarkup(t *testing.T) {
	for _, m := range []string{
		"**open bold", "_open italic", "a * b", "snake_case word", "[text](javascript:alert(1))",
		"[text](//evil.example)", "[text]", "[](/x)", "`open code", "two\nlines", "a ] b", `[x](/a"b)`,
	} {
		if err := Check(m); err == nil {
			t.Errorf("%q accepted", m)
		}
	}
	for _, m := range []string{"plain", "**b** _i_ `c` [l](/x) [e](https://e.org/a_b)", "(_Custom_)"} {
		if err := Check(m); err != nil {
			t.Errorf("%q: %v", m, err)
		}
	}
}

func TestNotEditable(t *testing.T) {
	for _, src := range []string{
		"<p>Has {expression}</p>", "<p>Has <span>span</span></p>", "<p>snake_case</p>", "<p class=\"ct\">classy</p>",
	} {
		if n := len(Paragraphs(src)); n != 0 {
			t.Errorf("%q: %d editable", src, n)
		}
	}
}

// With no change, the file comes back byte for byte; with a one-word change,
// only the line holding that word changes.
func TestApplyKeepsLineBreaks(t *testing.T) {
	same, total := 0, 0
	for name, src := range pages(t) {
		for _, p := range Paragraphs(src) {
			total++
			out, err := Apply(src, p, p.Markup)
			if err != nil {
				t.Fatal(err)
			}
			if out == src {
				same++
			} else {
				t.Logf("%s: not byte-identical: %q", name, p.Plain[:min(60, len(p.Plain))])
			}
		}
	}
	if same != total {
		t.Fatalf("only %d of %d paragraphs round-trip byte for byte", same, total)
	}
	t.Logf("%d of %d paragraphs round-trip byte for byte", same, total)

	src := pages(t)["../../web/src/routes/settings/+page.svelte"]
	p, ok := Find(src, "Companions: in the MeshCore app, open the radio settings, choose the USA/Canada preset, then change the frequency to 909.000. The preset then shows as Custom, which is expected.")
	if !ok {
		t.Fatal("not found")
	}
	// Fits on its line: only that line changes.
	if n := changedLines(t, src, p, strings.Replace(p.Markup, "909.000.", "909.0.", 1)); n != 1 {
		t.Fatalf("short edit changed %d lines, want 1", n)
	}
	// Overflows its line: the last word moves down, so two lines change and
	// nothing else.
	if n := changedLines(t, src, p, strings.Replace(p.Markup, "909.000.", "909.000 MHz.", 1)); n != 2 {
		t.Fatalf("overflowing edit changed %d lines, want 2", n)
	}
}

func changedLines(t *testing.T, src string, p Paragraph, markup string) int {
	t.Helper()
	out, err := Apply(src, p, markup)
	if err != nil {
		t.Fatal(err)
	}
	a, b := strings.Split(src, "\n"), strings.Split(out, "\n")
	if len(a) != len(b) {
		t.Fatalf("line count %d → %d", len(a), len(b))
	}
	n := 0
	for i := range a {
		if a[i] != b[i] {
			n++
		}
	}
	return n
}

// A long insertion still wraps, only where it has to.
func TestApplyRewrapsOnlyLongLines(t *testing.T) {
	src := "<section id=\"s\">\n\t<p>\n\t\tFirst line of the paragraph stays exactly as it was written here.\n\t\tSecond line gets a change.\n\t\tThird line stays.\n\t</p>\n</section>\n"
	p, ok := Find(src, "First line of the paragraph stays exactly as it was written here. Second line gets a change. Third line stays.")
	if !ok {
		t.Fatal("not found")
	}
	long := strings.Replace(p.Markup, "gets a change.", "gets a much longer change that will certainly not fit on one line of one hundred characters any more.", 1)
	out, err := Apply(src, p, long)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(out, "\n")
	if lines[2] != "\t\tFirst line of the paragraph stays exactly as it was written here." {
		t.Fatalf("first line changed: %q", lines[2])
	}
	if !strings.Contains(out, " Third line stays.\n\t</p>") {
		t.Fatalf("paragraph end lost:\n%s", out)
	}
	for _, l := range lines {
		if lineWidth(l) > Width {
			t.Fatalf("line too long: %q", l)
		}
	}
}
