// Shared filter state + ordering for the Nodes lists, so desktop (/nodes) and
// mobile (/m/nodes) constrain and sort the inventory identically. Each page
// creates its own instance; nothing is persisted.
import type { Node } from '$lib/api';
import { lastHeard } from '$lib/format';
import { favorites } from '$lib/favorites.svelte';
import { auth } from '$lib/auth.svelte';

/** Role values as the API reports them — NOT display labels. The mobile chips
 *  previously filtered on 'Companion', which no node ever reports, so that chip
 *  matched nothing; the value here is the wire value 'ChatNode'. */
export type RoleKey = 'all' | 'Repeater' | 'ChatNode' | 'RoomServer' | 'Sensor';

export const ROLE_OPTIONS: { key: RoleKey; label: string }[] = [
	{ key: 'all', label: 'All roles' },
	{ key: 'Repeater', label: 'Repeaters' },
	{ key: 'ChatNode', label: 'Companions' },
	{ key: 'RoomServer', label: 'Rooms' },
	{ key: 'Sensor', label: 'Sensors' }
];

const roleLabel = (k: RoleKey) => ROLE_OPTIONS.find((r) => r.key === k)?.label ?? '';

/** Which side of a sanctioned bridge a node sits on. 'far' is the segment
 *  reached only across the bridge — the API marks those with viaBridge, which is
 *  the ONLY reliable signal: a far-side node's own radio is deliberately blank,
 *  so filtering on frequency would match nothing. */
export type SegmentKey = 'all' | 'main' | 'far';

/** The far segment's frequency, as the operator declared it on the bridge —
 *  read off the nodes rather than hardcoded, since it differs per deployment
 *  and self-hosted installs may have no bridge at all. */
export function farSegmentFreq(nodes: Node[]): string {
	const r = nodes.find((n) => n.viaBridgeRadio)?.viaBridgeRadio;
	const f = r ? r.split(',')[0] : '';
	// To 3 decimals, like fmtRadio: a bare "909" reads as a different (or
	// truncated) setting next to a neighbouring "909.250".
	return f ? (+f).toFixed(3) : '';
}

/** Whether this deployment has any far-side node to filter on. */
export const hasFarSegment = (nodes: Node[]) => nodes.some((n) => n.viaBridge);

export class NodeFilters {
	query = $state('');
	role = $state<RoleKey>('all');
	segment = $state<SegmentKey>('all');
	favOnly = $state(false);
	claimedOnly = $state(false);
	/** 'heard' = most recent first (favourites pinned); 'name' = A to Z. */
	sort = $state<'heard' | 'name'>('heard');

	/** Filters in effect, excluding the search box (which is always visible). */
	get activeCount(): number {
		return (
			(this.role !== 'all' ? 1 : 0) +
			(this.segment !== 'all' ? 1 : 0) +
			(this.favOnly ? 1 : 0) +
			(this.claimedOnly ? 1 : 0)
		);
	}

	/** Reads the active filters back on the control itself, e.g. "Repeaters · Claimed",
	 *  so the constraint on the list is legible without opening the modal. */
	get summary(): string {
		const parts: string[] = [];
		if (this.role !== 'all') parts.push(roleLabel(this.role));
		// Deliberately generic: the frequency belongs on the control that knows
		// the node list, not in state that does not.
		if (this.segment === 'far') parts.push('Far side');
		if (this.segment === 'main') parts.push('Main network');
		if (this.favOnly) parts.push('Favorites');
		if (this.claimedOnly) parts.push('Claimed');
		return parts.join(' · ');
	}

	clear() {
		this.role = 'all';
		this.segment = 'all';
		this.favOnly = false;
		this.claimedOnly = false;
	}

	/** Apply the filters, then order the result. */
	apply(nodes: Node[]): Node[] {
		const term = this.query.trim().toLowerCase();
		const list = nodes.filter((n) => {
			if (this.favOnly && !favorites.has(n.publicKey)) return false;
			if (this.claimedOnly && !n.claimed) return false;
			if (this.role !== 'all' && n.role !== this.role) return false;
			if (this.segment === 'far' && !n.viaBridge) return false;
			if (this.segment === 'main' && n.viaBridge) return false;
			if (!term) return true;
			return (
				(n.name ?? '').toLowerCase().includes(term) || n.publicKey.toLowerCase().includes(term)
			);
		});

		// While searching, the best matches lead: keys that start with the text,
		// then names that do, then a match anywhere. The chosen order applies
		// within each group, so typing "a9" lists every A9… key first.
		const tier = (n: Node) =>
			!term ? 0 : n.publicKey.toLowerCase().startsWith(term) ? 0 : (n.name ?? '').toLowerCase().startsWith(term) ? 1 : 2;

		// A–Z as Contacts does it: letters first, then everything else under #.
		if (this.sort === 'name')
			return [...list].sort(
				(a, b) =>
					tier(a) - tier(b) ||
					+(indexLetter(a) === '#') - +(indexLetter(b) === '#') ||
					nameKey(a).localeCompare(nameKey(b))
			);

		// When filtering to claimed nodes, ownership leads: your own nodes first,
		// then other operators'. Otherwise favorites pin to the top. Ties break on
		// lastHeard — the same value the lists render in their "Heard" column, so
		// the order always matches what's on screen. Sorting on lastSeen instead
		// would put a relay-only node (recent relay, stale advert) below a node
		// showing an older "Heard", which reads as a broken sort.
		const rank = (n: Node) => ({
			mine: this.claimedOnly && auth.ownsNode(n.publicKey) ? 1 : 0,
			fav: favorites.has(n.publicKey) ? 1 : 0
		});
		return [...list].sort((a, b) => {
			const t = tier(a) - tier(b);
			if (t) return t;
			const ra = rank(a);
			const rb = rank(b);
			if (ra.mine !== rb.mine) return rb.mine - ra.mine;
			if (ra.fav !== rb.fav) return rb.fav - ra.fav;
			return (lastHeard(b) ?? '').localeCompare(lastHeard(a) ?? '');
		});
	}
}

/** What an A–Z list sorts and indexes by: the name, or the key when unnamed. */
export const nameKey = (n: Node) => (n.name || n.publicKey).trim().toLocaleLowerCase();

/** The index letter for a row: A–Z, or # for anything else (digits, emoji). */
export function indexLetter(n: Node): string {
	const c = nameKey(n).normalize('NFD').charAt(0).toUpperCase();
	return c >= 'A' && c <= 'Z' ? c : '#';
}
