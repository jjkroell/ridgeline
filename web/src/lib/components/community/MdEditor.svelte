<!-- Markdown textarea with a server-rendered preview tab (same renderer as the
     saved page, so the preview is exactly what will be shown). -->
<script lang="ts">
	import { auth } from '$lib/auth.svelte';
	import { community } from '$lib/community';
	import Markdown from './Markdown.svelte';

	interface Props {
		value: string;
		rows?: number;
		placeholder?: string;
		maxlength?: number;
		/** Show the wiki-link hint (wiki pages) as well as the node hint. */
		wiki?: boolean;
	}
	let { value = $bindable(), rows = 6, placeholder = '', maxlength, wiki = false }: Props = $props();

	let tab = $state<'write' | 'preview'>('write');
	let html = $state('');
	let err = $state('');

	async function preview() {
		tab = 'preview';
		err = '';
		html = '';
		try {
			html = (await community.preview(auth.csrf, value)).html;
		} catch (e) {
			err = e instanceof Error ? e.message : String(e);
		}
	}
</script>

<div class="border-line/70 rounded-[var(--radius)] border">
	<div class="border-line/70 flex items-center gap-1 border-b px-2 py-1 text-xs">
		<button
			type="button"
			onclick={() => (tab = 'write')}
			class="rounded px-2.5 py-1 font-600 {tab === 'write' ? 'bg-signal/15 text-signal' : 'text-fg-faint hover:text-fg'}"
			>Write</button
		>
		<button
			type="button"
			onclick={preview}
			disabled={!value.trim()}
			class="rounded px-2.5 py-1 font-600 disabled:opacity-40 {tab === 'preview'
				? 'bg-signal/15 text-signal'
				: 'text-fg-faint hover:text-fg'}">Preview</button
		>
		<span class="text-fg-faint ml-auto hidden sm:inline">
			Markdown · <code>[[node:0E4CC2]]</code>{#if wiki} · <code>[[Page title]]</code>{/if}
		</span>
	</div>
	{#if tab === 'write'}
		<textarea
			bind:value
			{rows}
			{placeholder}
			{maxlength}
			class="bg-ink-2/60 text-fg block w-full resize-y rounded-b-[var(--radius)] px-3 py-2.5 font-mono text-sm leading-relaxed outline-none"
		></textarea>
	{:else}
		<div class="min-h-24 px-4 py-3">
			{#if err}<p class="text-coral text-sm">{err}</p>
			{:else if html}<Markdown {html} />
			{:else}<p class="text-fg-faint text-sm">Rendering…</p>{/if}
		</div>
	{/if}
</div>
