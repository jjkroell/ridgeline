// The Add-channel window's list of discovered channels: grouped by how each was
// found, and narrowed by whatever is typed in the name box.
import { CHANNEL_SOURCES, type DiscoveredChannel } from '$lib/api';

export interface ChannelGroup {
	id: string;
	label: string;
	color: string;
	help: string;
	channels: DiscoveredChannel[];
}

const OTHER = { id: 'other', label: 'Other', color: 'text-fg-dim', help: 'How this channel was found is not recorded.' };

/** What was typed, as a search: no leading '#', case ignored. */
export function channelQuery(typed: string): string {
	return typed.trim().replace(/^#+/, '').trim().toLowerCase();
}

/**
 * The discovered channels this browser doesn't have yet, in CHANNEL_SOURCES
 * order and A–Z within a group. Empty groups are left out. `mine` holds the
 * names already added, with their leading '#'.
 */
export function groupChannels(discovered: DiscoveredChannel[], mine: string[], typed = ''): ChannelGroup[] {
	const have = new Set(mine.map((n) => n.toLowerCase()));
	const q = channelQuery(typed);
	const left = discovered
		.filter((d) => !have.has('#' + d.name.toLowerCase()) && d.name.toLowerCase().includes(q))
		.sort((a, b) => a.name.localeCompare(b.name, undefined, { numeric: true }));
	const known = new Set(CHANNEL_SOURCES.map((s) => s.id));
	return [...CHANNEL_SOURCES, OTHER]
		.map((s) => ({
			...s,
			channels: left.filter((d) => (s === OTHER ? !known.has(d.source) : d.source === s.id))
		}))
		.filter((g) => g.channels.length > 0);
}

/** Hashtag channels already added that match the search (none while it is empty). */
export function addedMatches(mine: string[], typed: string): string[] {
	const q = channelQuery(typed);
	return q ? mine.filter((n) => n.startsWith('#') && n.slice(1).toLowerCase().includes(q)) : [];
}
