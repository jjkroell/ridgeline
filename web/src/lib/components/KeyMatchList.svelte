<script lang="ts">
	// The known nodes a one-byte key hash could be, companions first (only a
	// companion sends requests and messages). A shortlist, not an identification.
	import type { KeyMatch } from '$lib/api';
	import { ago, roleLabel, roleColor } from '$lib/format';

	let { nodes = [] }: { nodes?: KeyMatch[] } = $props();
	const sorted = $derived([...nodes].sort((a, b) => Number(b.role === 'ChatNode') - Number(a.role === 'ChatNode')));
</script>

{#each sorted as n, i (n.pubkey)}{i > 0 ? ', ' : ''}<span class="whitespace-nowrap"
		><a href="/nodes/{n.pubkey}" class="hover:text-signal text-fg">{n.name || n.pubkey.slice(0, 8)}</a
		>{#if n.role}{' '}<span class="text-[0.62rem]" style="color:{roleColor(n.role)}">{roleLabel(n.role)}</span>{/if}</span
	>{#if n.lastSeen}<span class="text-fg-faint">{' · '}<span class="whitespace-nowrap">heard {ago(n.lastSeen)} ago</span></span>{/if}{:else}<span class="text-fg-faint">no known node</span>{/each}
