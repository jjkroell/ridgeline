<script lang="ts">
	// Before/after of a suggested edit: words removed struck through in red,
	// words added underlined in green. Spaces at the edge of a change are shown
	// plain, and a removal is kept apart from the addition that replaces it.
	import { wordDiff } from '$lib/word-diff';
	let { before, after }: { before: string; after: string } = $props();
	const parts = $derived(
		wordDiff(before, after).flatMap((p, i, all) => {
			if (p.kind === 'same') return [p];
			const m = p.text.match(/^(\s*)([\s\S]*?)(\s*)$/)!;
			const out: { kind: 'same' | 'del' | 'add'; text: string }[] = [];
			if (m[1]) out.push({ kind: 'same', text: m[1] });
			out.push({ kind: p.kind, text: m[2] });
			if (m[3]) out.push({ kind: 'same', text: m[3] });
			else if (p.kind === 'del' && all[i + 1]?.kind === 'add') out.push({ kind: 'same', text: ' ' });
			return out;
		})
	);
</script>

<p class="text-fg text-sm leading-relaxed break-words whitespace-pre-wrap">
	{#each parts as p, i (i)}{#if p.kind === 'same'}<span class="text-fg-dim">{p.text}</span>{:else if p.kind === 'del'}<del
				class="text-coral bg-coral/10 decoration-coral/70 rounded-sm">{p.text}</del
			>{:else}<ins class="text-signal bg-signal/10 decoration-signal/70 rounded-sm underline">{p.text}</ins>{/if}{/each}
</p>
