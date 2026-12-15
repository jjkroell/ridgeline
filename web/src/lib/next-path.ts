// Where to go after signing in: the ?next= path, if it's a page on this site.
// Only a plain local path is allowed ("/contact?tab=suggest"), never another
// origin ("//evil.example", "https://…", "/\\evil"), so a crafted sign-in link
// can't bounce someone off the site.
export function safePath(n: string | null | undefined): string | null {
	if (!n || !n.startsWith('/') || n.startsWith('//') || n.includes('\\') || /[\u0000-\u001f]/.test(n)) return null;
	return n;
}

export function nextPath(url: URL, fallback: string): string {
	return safePath(url.searchParams.get('next')) ?? fallback;
}

// Creating an account goes through an emailed confirmation link, usually
// opened in a new tab, so ?next= is lost on the way. The page they came from
// is remembered in this browser for a day, and the confirmation page takes
// them back there.
const KEY = 'ridgeline-after-signup';
export function rememberNext(url: URL) {
	const n = safePath(url.searchParams.get('next'));
	try {
		if (n) localStorage.setItem(KEY, JSON.stringify({ n, at: Date.now() }));
	} catch {
		/* private mode */
	}
}
export function takeRememberedNext(fallback: string): string {
	try {
		const v = JSON.parse(localStorage.getItem(KEY) ?? 'null');
		localStorage.removeItem(KEY);
		if (v && Date.now() - v.at < 86_400_000) return safePath(v.n) ?? fallback;
	} catch {
		/* ignore */
	}
	return fallback;
}
