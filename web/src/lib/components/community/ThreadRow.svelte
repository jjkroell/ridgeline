<script lang="ts">
	import { ago } from '$lib/format';
	import type { Thread } from '$lib/community';
	interface Props {
		t: Thread;
		showCategory?: boolean;
	}
	let { t, showCategory = false }: Props = $props();
	const href = $derived(t.nodePubkey ? `/nodes/${t.nodePubkey}#discussion` : `/forum/t/${t.id}`);
</script>

<li class="border-line/50 flex items-center gap-3 border-b px-1 py-3 last:border-b-0">
	<div class="min-w-0 flex-1">
		<div class="flex items-center gap-2">
			{#if t.pinned}<span class="text-amber text-xs" title="Pinned">📌</span>{/if}
			{#if t.locked}<span class="text-fg-faint text-xs" title="Locked">🔒</span>{/if}
			{#if t.hidden}<span class="bg-coral/15 text-coral rounded-full px-1.5 text-[0.6rem] font-600">Hidden</span>{/if}
			<a {href} class="text-fg hover:text-signal truncate font-600">{t.title}</a>
		</div>
		<p class="text-fg-faint mt-0.5 truncate text-xs">
			{#if showCategory}<span class="text-fg-dim">{t.categoryName}</span> · {/if}
			{t.author.name} · {ago(t.createdAt)}
		</p>
	</div>
	<div class="text-right text-xs">
		<p class="text-fg-dim font-600">{t.replies} {t.replies === 1 ? 'reply' : 'replies'}</p>
		<p class="text-fg-faint mt-0.5" title={new Date(t.lastPostAt).toLocaleString('en-CA')}>
			{t.replies ? `${t.lastAuthor.name} · ` : ''}{ago(t.lastPostAt)}
		</p>
	</div>
</li>
