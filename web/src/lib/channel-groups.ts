// The Add-channel window's list of discovered channels: grouped by how each was
// found, and narrowed by whatever is typed in the name box. Searching ignores
// capitals; everything else goes by exact spelling, because a hashtag channel's
// key is a hash of its name: #Test and #test are separate channels.
import { CHANNEL_SOURCES, type DiscoveredChannel } from '$lib/api';
import { confirmer, highlight } from '$lib/confirm.svelte';

export interface ChannelGroup {
	id: string;
	label: string;
	color: string;
	help: string;
	channels: DiscoveredChannel[];
}

const OTHER = { id: 'other', label: 'Other', color: 'text-fg-dim', help: 'How this channel was found is not recorded.' };

/** The channel name in what was typed, exactly as spelled, without its '#'. */
function typedName(typed: string): string {
	return typed.trim().replace(/^#+/, '').trim();
}

/** What was typed, as a search: no leading '#', case ignored. */
export function channelQuery(typed: string): string {
	return typedName(typed).toLowerCase();
}

/**
 * The discovered channels this browser doesn't have yet, in CHANNEL_SOURCES
 * order and A–Z within a group. Empty groups are left out. `mine` holds the
 * names already added, with their leading '#'.
 */
export function groupChannels(discovered: DiscoveredChannel[], mine: string[], typed = ''): ChannelGroup[] {
	const have = new Set(mine);
	const q = channelQuery(typed);
	const left = discovered
		.filter((d) => !have.has('#' + d.name) && d.name.toLowerCase().includes(q))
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

/**
 * Ask for a second look at a name typed by hand: a misspelt one still adds, but
 * stays silent forever. Names the same channels with other capitals, if any.
 * Resolves true straight away when the spelling needs no check: it is a
 * discovered channel's exact name, or already added (the add then says so).
 */
export async function confirmSpelling(typed: string, discovered: DiscoveredChannel[], mine: string[]): Promise<boolean> {
	const name = '#' + typedName(typed);
	const known = new Set([...discovered.map((d) => '#' + d.name), ...mine.filter((n) => n.startsWith('#'))]);
	if (name === '#' || known.has(name)) return true;
	const alike = [...known].filter((n) => n.toLowerCase() === name.toLowerCase());
	// Let go of the name box: a second Enter would submit it again, and on a
	// phone the keyboard would cover the question.
	(document.activeElement as HTMLElement | null)?.blur();
	return confirmer.ask({
		title: `Add ${highlight(name)}?`,
		message: alike.length
			? `Ridgeline already knows ${alike.map(highlight).join(' and ')}. Capital letters make it a different channel, so you would not see the same messages.\n\nIf you meant ${alike.length > 1 ? 'one of those' : 'that one'}, choose Go back.`
			: 'Please check the spelling. It has to match exactly, including capital letters: #Test and #test are different channels.',
		confirmLabel: `Add ${name}`,
		cancelLabel: 'Go back'
	});
}
