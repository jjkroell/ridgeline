// use:portal draws an element straight under <body>. For phone sheets: inside
// the phone layout's scrolling <main> the tab bar paints over their bottom,
// and main's touch handlers (pull to refresh, edge swipe back) would see their
// scrolling.
export function portal(node: HTMLElement) {
	document.body.appendChild(node);
	return { destroy: () => node.remove() };
}
