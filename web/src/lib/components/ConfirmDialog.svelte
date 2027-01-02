<script lang="ts">
	// Renders the confirmer singleton's current dialog. Mount once per root
	// layout. Uses the shared Modal shell for backdrop / Escape / click-outside.
	// Drawn last under <body> each time it opens, so it lands on top of a modal
	// that asked the question rather than behind it.
	import Modal from './Modal.svelte';
	import { portal } from '$lib/portal';
	import { confirmer, highlightParts } from '$lib/confirm.svelte';

	const s = $derived(confirmer.state);
</script>

{#snippet marked(text: string)}{#each highlightParts(text) as part, i (i)}{#if i % 2}<span class="text-signal font-700">{part}</span>{:else}{part}{/if}{/each}{/snippet}

{#if s.open}
	<div use:portal>
	<Modal onclose={() => confirmer.cancel()} maxWidth={s.code ? 'md:max-w-[34rem]' : undefined}>
		<div class="px-6 py-5">
			<h2 class="font-display text-fg text-lg font-700 break-words">{@render marked(s.title)}</h2>
			{#if s.message}
				<p class="text-fg-dim mt-2 text-sm leading-relaxed break-words whitespace-pre-line">{@render marked(s.message)}</p>
			{/if}
			{#if s.code}
				<div
					class="border-line/70 bg-ink-2/60 mt-3 overflow-x-auto rounded-[var(--radius)] border px-3 py-2 text-center"
				>
					<code
						class="font-mono {s.danger
							? 'text-coral'
							: 'text-signal'} text-[0.6875rem] leading-relaxed whitespace-nowrap">{s.code}</code
					>
				</div>
			{/if}
		</div>
		<div class="border-line/70 flex items-center justify-end gap-3 border-t px-6 py-4">
			{#if !s.notice}
				<button
					onclick={() => confirmer.cancel()}
					class="text-fg-dim hover:text-fg rounded-[var(--radius)] px-4 py-2 text-sm font-600 transition-colors"
					>{s.cancelLabel ?? 'Cancel'}</button
				>
			{/if}
			<button
				onclick={() => confirmer.confirm()}
				class="rounded-[var(--radius)] border px-4 py-2 text-sm font-600 transition-colors {s.danger
					? 'border-coral/40 text-coral hover:bg-coral/15'
					: 'border-signal/40 bg-signal/15 text-signal hover:bg-signal/25'}"
				>{s.confirmLabel ?? (s.notice ? 'OK' : 'Confirm')}</button
			>
		</div>
	</Modal>
	</div>
{/if}
