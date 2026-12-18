// Map notices: markers an admin put on nodes (so far only "repeating advert",
// see RepeatsPanel) with an explanation one tap away. Polled while a map is
// open; the modal (NodeNoticeModal, mounted in both layouts) opens from a
// marker. Kept apart from the #sos ring code on purpose — #sos support ends
// 2027-01-31 and this must outlive it.
import { notices as noticesApi, type MapNotice } from './api';

const POLL_MS = 60_000;

class NodeNotices {
	list = $state<MapNotice[]>([]);
	/** The notice whose explanation is open, if any. */
	open = $state<MapNotice | null>(null);
	#users = 0;
	#timer: ReturnType<typeof setInterval> | undefined;

	async load() {
		try {
			this.list = await noticesApi.list();
			if (this.open) this.open = this.list.find((n) => n.publicKey === this.open!.publicKey) ?? this.open;
		} catch {
			/* keep what we had; the next poll tries again */
		}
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
