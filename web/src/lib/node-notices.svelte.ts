// Map notices: markers an admin put on nodes (so far only "repeating advert",
// see RepeatsPanel) with an explanation one tap away. Polled while a map is
// open; the modal (NodeNoticeModal, mounted in the root layout) opens from a
// marker. Kept apart from the #sos ring code on purpose — #sos support ends
// 2027-01-31 and this must outlive it.
//
// A signed-in user can hide a marker on their own maps (stored on their
// account, so it follows them between devices). A node's owner always sees
// it. Hides are cleared server-side when the admin takes the marker off.
import { notices as noticesApi, type MapNotice } from './api';
import { auth } from './auth.svelte';
import { confirmer } from './confirm.svelte';

const POLL_MS = 60_000;

class NodeNotices {
	list = $state<MapNotice[]>([]);
	/** Uppercase pubkeys this account has hidden. Empty when signed out. */
	hidden = $state<Set<string>>(new Set());
	/** The notice whose explanation is open, if any. */
	open = $state<MapNotice | null>(null);
	#users = 0;
	#timer: ReturnType<typeof setInterval> | undefined;
	#hidesFor: number | null = null;

	/** What the maps draw: everything, minus what this account hid (never the
	 *  user's own nodes). */
	get visible(): MapNotice[] {
		return this.list.filter((n) => !this.isHidden(n.publicKey));
	}

	isHidden(key: string): boolean {
		const k = key.toUpperCase();
		return !!auth.user && this.hidden.has(k) && !auth.ownsNode(k);
	}

	async load() {
		try {
			this.list = await noticesApi.list();
			if (this.open) this.open = this.list.find((n) => n.publicKey === this.open!.publicKey) ?? this.open;
		} catch {
			/* keep what we had; the next poll tries again */
		}
		await this.loadHides();
	}

	/** Fetch this account's hides once per signed-in account (not every poll). */
	async loadHides(force = false) {
		const id = auth.user?.id ?? null;
		if (id === null) {
			this.hidden = new Set();
			this.#hidesFor = null;
			return;
		}
		if (!force && id === this.#hidesFor) return;
		try {
			const r = await noticesApi.hidden();
			this.hidden = new Set(r.hidden.map((k) => k.toUpperCase()));
			this.#hidesFor = id;
		} catch {
			/* not fatal: markers just show */
		}
	}

	async setHidden(key: string, hide: boolean) {
		const k = key.toUpperCase();
		await noticesApi.setHidden(auth.csrf, k, hide);
		const next = new Set(this.hidden);
		if (hide) next.add(k);
		else next.delete(k);
		this.hidden = next;
	}

	/** A map mounted: start polling. Returns the matching stop. */
	watch(): () => void {
		if (this.#users++ === 0) {
			this.load();
			this.#timer = setInterval(() => this.load(), POLL_MS);
		}
		return () => {
			if (--this.#users === 0) clearInterval(this.#timer);
		};
	}

	show(key: string) {
		this.open = this.list.find((n) => n.publicKey === key) ?? null;
	}
	close() {
		this.open = null;
	}
	has(key: string) {
		return this.list.some((n) => n.publicKey === key.toUpperCase());
	}
}

export const nodeNotices = new NodeNotices();

/** Ask the admin before a marker goes on or off, saying exactly what will
 *  happen — above all whether the node's owner gets an email — so a slip of
 *  the finger can be backed out of before anything is sent or shown. */
export async function confirmMarkerChange(o: {
	name: string;
	on: boolean;
	/** Has a verified owner on Ridgeline (they get emailed). */
	claimed: boolean;
	/** Still repeating right now. */
	active?: boolean;
}): Promise<boolean> {
	const parts: string[] = [];
	if (o.on) {
		parts.push(`Everyone will see a marker on ${o.name} on the maps, with an explanation of what's wrong.`);
		parts.push(
			o.claimed
				? 'Its owner will be emailed now to let them know, and again when the marker comes off.'
				: 'Nobody has claimed this node on Ridgeline, so no one is emailed.'
		);
	} else {
		parts.push(`The marker comes off ${o.name} on everyone's maps.`);
		if (o.claimed) {
			parts.push(
				o.active
					? "Its owner will be emailed that the marker is off. It's still repeating right now, so the email will say it may still need a look."
					: 'Its owner will be emailed that it looks fixed.'
			);
		} else {
			parts.push('Nobody has claimed this node, so no one is emailed.');
		}
	}
	return confirmer.ask({
		title: o.on ? `Put a marker on ${o.name}?` : `Take the marker off ${o.name}?`,
		message: parts.join(' '),
		confirmLabel: o.on ? (o.claimed ? 'Put it on and email the owner' : 'Put the marker on') : o.claimed ? 'Take it off and email the owner' : 'Take it off',
		cancelLabel: 'Cancel'
	});
}
