// Where to go after signing in: the ?next= path, if it's a page on this site.
// Only a plain local path is allowed ("/contact?tab=suggest"), never another
// origin ("//evil.example", "https://…", "/\\evil"), so a crafted sign-in link
// can't bounce someone off the site.
export function nextPath(url: URL, fallback: string): string {
	const n = url.searchParams.get('next') ?? '';
	if (!n.startsWith('/') || n.startsWith('//') || n.includes('\\') || /[\u0000-\u001f]/.test(n)) return fallback;
	return n;
}
