<!--
  One foldable section of the live map's "Map Control" panel (Node types,
  Packet types, Speed, Audio): a header with a short summary of the setting
  ("3 of 4", "1×", "Off") that opens and closes the controls below it.
  Open/closed is remembered per section in this browser.
-->
<script lang="ts">
	import { onMount, type Snippet } from 'svelte';

	let {
		id,
		title,
		summary = '',
		changed = false,
		defaultOpen = true,
		children
	}: {
		/** Storage key part: ridgeline-mapctl-<id>. */
		id: string;
		title: string;
		/** Shown on the right of the header, e.g. "All" or "1×". */
		summary?: string;
		/** Not the default setting: the summary is highlighted. */
		changed?: boolean;
		defaultOpen?: boolean;
		children: Snippet;
	} = $props();

	const key = $derived(`ridgeline-mapctl-${id}`);
	let open = $state(true);
	onMount(() => {
		open = defaultOpen;
		try {
			const v = localStorage.getItem(key);
			if (v === '1' || v === '0') open = v === '1';
		} catch {
			/* default */
		}
	});
	function fold() {
		open = !open;
		try {
			localStorage.setItem(key, open ? '1' : '0');
		} catch {
			/* not remembered */
		}
	}
</script>

<div class="border-line/60 mt-2 border-t pt-2 first:mt-0 first:border-t-0 first:pt-0">
	<button onclick={fold} aria-expanded={open} class="label hover:text-fg flex w-full items-center justify-between gap-1 transition-colors {open ? 'mb-1.5' : ''}">
		<span class="whitespace-nowrap">{title}</span>
		<span class="flex min-w-0 items-center gap-1 normal-case tnum {changed ? 'text-signal' : 'text-fg-faint'}">
			<span class="truncate">{summary}</span>
			<svg viewBox="0 0 24 24" class="h-3 w-3 shrink-0 transition-transform {open ? '' : '-rotate-90'}" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M6 9l6 6 6-6" /></svg>
		</span>
	</button>
	{#if open}{@render children()}{/if}
</div>
