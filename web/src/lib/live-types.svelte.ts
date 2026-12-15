// Which packet types the live maps animate (Map Control's "Packet types", or
// the Types button on a phone). Uses the Live feed's type groups (Adverts,
// Channel, DMs…). Stored as the HIDDEN groups, so a type added later shows up
// by default. Shared by /live-map, /m/live-map and the WebGL-free fallback
// (the filter sits in the pulse engine); remembered in this browser.
import { FEED_TYPES, feedTypeOf } from '$lib/feed-filter.svelte';

const KEY = 'ridgeline-livemap-hidden-types';
const IDS = new Set<string>(FEED_TYPES.map((t) => t.id));

/** Dot colour per group, matching the packet tags (PayloadTag). */
export const TYPE_COLOR: Record<string, string> = {
	advert: 'var(--color-signal)',
	channel: 'var(--color-violet)',
	dm: 'var(--color-sky)',
	ack: 'var(--color-fg-dim)',
	path: 'var(--color-fg-dim)',
	trace: 'var(--color-amber)',
	request: 'var(--color-lime)',
	control: 'var(--color-fg-faint)',
	other: 'var(--color-fg-faint)'
};

class LiveTypes {
	hidden = $state<string[]>([]);
	#loaded = false;

	load() {
		if (this.#loaded || typeof localStorage === 'undefined') return;
		this.#loaded = true;
		try {
			const v = JSON.parse(localStorage.getItem(KEY) ?? '[]');
			if (Array.isArray(v)) this.hidden = v.filter((id) => typeof id === 'string' && IDS.has(id));
		} catch {
			/* storage blocked or garbled: show everything */
		}
	}

	#save() {
		try {
			if (this.hidden.length) localStorage.setItem(KEY, JSON.stringify(this.hidden));
			else localStorage.removeItem(KEY);
		} catch {
			/* not remembered, still applies */
		}
	}

	toggle(id: string) {
		this.hidden = this.hidden.includes(id) ? this.hidden.filter((h) => h !== id) : [...this.hidden, id];
		this.#save();
	}

	/** Show only this group (or everything again, if it's already the only one). */
	only(id: string) {
		const rest = FEED_TYPES.map((t) => t.id).filter((t) => t !== id);
		const already = this.hidden.length === rest.length && rest.every((t) => this.hidden.includes(t));
		this.hidden = already ? [] : rest;
		this.#save();
	}

	showAll() {
		this.hidden = [];
		this.#save();
	}

	isShown(id: string) {
		return !this.hidden.includes(id);
	}

	/** Should a packet of this payload type be drawn? */
	shows(payloadType: string) {
		return this.hidden.length === 0 || !this.hidden.includes(feedTypeOf(payloadType));
	}

	get summary() {
		const n = FEED_TYPES.length - this.hidden.length;
		return n === FEED_TYPES.length ? 'All' : `${n} of ${FEED_TYPES.length}`;
	}
}

export const liveTypes = new LiveTypes();
