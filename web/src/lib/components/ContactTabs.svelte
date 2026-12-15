<script lang="ts">
	// Contact us: "Send a message" (anyone) or "Suggest a change" (members; see
	// SuggestForm). ?tab=suggest opens the second.
	import { page } from '$app/state';
	import { replaceState } from '$app/navigation';
	import ContactForm from './ContactForm.svelte';
	import SuggestForm from './SuggestForm.svelte';

	let { mobile = false }: { mobile?: boolean } = $props();
	let tab = $state<'message' | 'suggest'>(page.url.searchParams.get('tab') === 'suggest' ? 'suggest' : 'message');
	function pick(t: 'message' | 'suggest') {
		tab = t;
		const u = new URL(page.url);
		if (t === 'suggest') u.searchParams.set('tab', 'suggest');
		else u.searchParams.delete('tab');
		replaceState(u, page.state);
	}
	const tabs = [
		{ id: 'message', label: 'Send a message' },
		{ id: 'suggest', label: 'Suggest a change' }
	] as const;
</script>

<div data-seg class="border-line mb-5 flex overflow-hidden border text-sm {mobile ? 'rounded-full p-0.5' : 'bg-panel rounded-[var(--radius)]'}" role="tablist" aria-label="Contact">
	{#each tabs as t (t.id)}
		<button
			type="button"
			role="tab"
			aria-selected={tab === t.id}
			onclick={() => pick(t.id)}
			class="flex-1 px-3 py-2 font-600 transition-colors {mobile ? 'rounded-full' : ''} {tab === t.id
				? 'bg-signal/15 text-signal'
				: 'text-fg-dim hover:text-fg'}">{t.label}</button
		>
	{/each}
</div>

{#if tab === 'message'}
	<ContactForm {mobile} />
{:else}
	<SuggestForm {mobile} />
{/if}
