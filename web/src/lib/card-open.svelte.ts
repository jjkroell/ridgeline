// Open/closed state for an admin-console card, remembered per card in this
// browser. A card is a <section data-card-closed={…}> whose first child is its
// header: app.css hides everything after the header (and anything marked
// data-card-detail inside it) while it's closed.

const PREFIX = 'ridgeline-admin-card-';

export interface CardOpen {
	readonly open: boolean;
	/** For the section: present (empty) when closed, absent when open. */
	readonly closedAttr: '' | undefined;
	toggle(): void;
}

export function cardOpen(key: string, initial = true): CardOpen {
	let open = $state(initial);
	try {
		const v = localStorage.getItem(PREFIX + key);
		if (v !== null) open = v === '1';
	} catch {
		/* storage blocked: every card starts open */
	}
	return {
		get open() {
			return open;
		},
		get closedAttr() {
			return open ? undefined : '';
		},
		toggle() {
			open = !open;
			try {
				localStorage.setItem(PREFIX + key, open ? '1' : '0');
			} catch {
				/* not remembered, still toggles */
			}
		}
	};
}
