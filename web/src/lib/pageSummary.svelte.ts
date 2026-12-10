// Live page summaries (internal/api/page_summary.go): one current sentence for
// the page header and a few paragraphs for the collapsed "About this page"
// section. They are written by the server so the data pages carry real text even
// when their /api/ data hasn't loaded, which is all a search engine ever sees
// (robots.txt keeps crawlers out of /api/). People see exactly the same text.
//
// A first load gets its page's summary in the shell (#ridgeline-page-summary);
// client-side navigations fetch /api/page-summary.

export interface PageSummary {
	path: string;
	live?: string;
	about?: string[];
	listTitle?: string;
	list?: string[];
	updated: string;
}

// Keep in step with the cases in pageSummaryFor.
const SUMMARY_PATHS = new Set(['/', '/nodes', '/map', '/live', '/live-map', '/analytics', '/topology', '/channels', '/observers']);

const cache = new Map<string, PageSummary | null>();
let embeddedRead = false;

function readEmbedded() {
	if (embeddedRead || typeof document === 'undefined') return;
	embeddedRead = true;
	const el = document.getElementById('ridgeline-page-summary');
	if (!el?.textContent) return;
	try {
		const s = JSON.parse(el.textContent) as PageSummary;
		if (s?.path) cache.set(s.path, s);
	} catch {
		/* a malformed summary just means none */
	}
}

class PageSummaryState {
	current = $state<PageSummary | null>(null);

	/** Make `current` the summary for path (null while loading or if it has none). */
	async load(path: string) {
		readEmbedded();
		if (!SUMMARY_PATHS.has(path)) {
			this.current = null;
			return;
		}
		if (cache.has(path)) {
			this.current = cache.get(path) ?? null;
			return;
		}
		this.current = null;
		let s: PageSummary | null = null;
		try {
			const r = await fetch('/api/page-summary?path=' + encodeURIComponent(path));
			if (r.ok) s = (await r.json()) as PageSummary;
		} catch {
			/* offline: the page simply has no summary */
		}
		if (s) cache.set(path, s); // a failed fetch is retried on the next visit
		if (location.pathname === path) this.current = s;
	}

	/** The summary for path, if it is the one loaded. */
	for(path: string): PageSummary | null {
		return this.current?.path === path ? this.current : null;
	}
}

export const pageSummary = new PageSummaryState();
