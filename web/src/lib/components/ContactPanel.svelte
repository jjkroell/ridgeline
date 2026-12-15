<script lang="ts">
	// Admin → Contact messages: everything sent through the Contact us form,
	// the ones waiting on us first. Each opens at /admin/contact/<id>, where
	// admins add notes and answer by email. Shared by /admin and /m/admin like
	// the other admin panels; `compact` switches to the mobile card chrome.
	import CardToggle from './CardToggle.svelte';
	import { cardOpen } from '$lib/card-open.svelte';
	import { onMount } from 'svelte';
	import { adminContact, type ContactThread } from '$lib/api';
	import { ago } from '$lib/format';

	let { compact = false }: { compact?: boolean } = $props();
	const shell = $derived(
		compact ? 'border-line/60 bg-panel mb-3 rounded-2xl border overflow-hidden' : 'panel rise overflow-hidden'
	);
	const pad = $derived(compact ? 'px-4' : 'px-5');

	let threads = $state<ContactThread[]>([]);
	let waiting = $state(0);
	let loaded = $state(false);
	let error = $state('');
	let showAll = $state(false);
	const SHOWN = 8;

	async function load() {
		try {
			const r = await adminContact.list();
			threads = r.threads;
			waiting = r.waiting;
			error = '';
		} catch (e) {
			error = String((e as Error).message ?? e);
		} finally {
			loaded = true;
		}
	}
	onMount(load);

	function status(t: ContactThread): { text: string; cls: string } {
		if (t.ghIssue && t.ghState === 'closed')
			return t.ghReason === 'completed'
				? { text: `Done · #${t.ghIssue}`, cls: 'text-signal' }
				: { text: `Closed · #${t.ghIssue}`, cls: 'text-fg-faint' };
		if (t.ghIssue && !t.waiting) return { text: `On GitHub · #${t.ghIssue}`, cls: 'text-signal' };
		if (t.waiting && t.lastInboundAt && t.replies) return { text: `They replied ${ago(t.lastInboundAt)}`, cls: 'text-amber' };
		if (t.waiting) return { text: 'Not answered yet', cls: 'text-amber' };
		if (t.replies) return { text: `Answered ${ago(t.repliedAt)}`, cls: 'text-signal' };
		return { text: 'Marked handled', cls: 'text-fg-faint' };
	}
	const shown = $derived(showAll ? threads : threads.slice(0, SHOWN));
	const card = cardOpen('contact');
</script>

<section class={shell} data-card-closed={card.closedAttr}>
	<div class="border-line/70 flex items-start gap-3 border-b {pad} {compact ? 'py-3' : 'py-3.5'}">
		<div class="min-w-0 flex-1">
			<div class="flex flex-wrap items-center gap-2">
				<CardToggle {card}>
					<h2 class="font-display text-fg font-700 tracking-wide {compact ? 'text-xs' : 'text-sm'}">CONTACT MESSAGES &amp; SUGGESTIONS</h2>
				</CardToggle>
				{#if waiting}
					<span class="bg-amber/15 text-amber rounded-full px-2 py-0.5 text-xs font-600">{waiting} waiting on us</span>
				{/if}
			</div>
			<p data-card-detail class="text-fg-dim mt-1 text-xs">
				From the <a href="/contact" class="text-signal hover:underline">Contact us</a> page. Only admins see them; a
				suggestion reaches GitHub only when an admin sends it.
			</p>
		</div>
		<button data-card-detail onclick={load} class="text-fg-dim hover:text-fg text-xs">Refresh</button>
	</div>
	{#if error}
		<p class="text-coral {pad} py-3 text-xs">{error}</p>
	{:else if loaded && !threads.length}
		<p class="text-fg-faint {pad} py-3 text-xs">No messages or suggestions yet.</p>
	{:else}
		<ul class="divide-line/60 divide-y">
			{#each shown as t (t.id)}
				{@const st = status(t)}
				<li>
					<a href="/admin/contact/{t.id}" class="hover:bg-ink-2/60 flex items-center gap-3 {pad} py-2.5 transition-colors">
						<span
							class="h-2 w-2 shrink-0 rounded-full {t.waiting ? 'bg-amber' : 'bg-line'}"
							title={t.waiting ? 'Waiting on us' : 'Nothing to do'}
						></span>
						<span class="min-w-0 flex-1">
							<span class="flex items-baseline gap-2">
								<span class="text-fg truncate text-sm {t.waiting ? 'font-700' : 'font-600'}">{t.name || 'No name given'}</span>
								{#if t.kind === 'suggestion'}<span class="bg-violet/15 text-violet shrink-0 rounded-full px-1.5 py-0.5 text-[0.6rem] font-600">Suggestion</span>
								{:else if t.kind === 'edit'}<span class="bg-violet/15 text-violet shrink-0 rounded-full px-1.5 py-0.5 text-[0.6rem] font-600">Edit</span>
								{:else if t.userId}<span class="bg-signal/15 text-signal shrink-0 rounded-full px-1.5 py-0.5 text-[0.6rem] font-600">Member</span>{/if}
							</span>
							<span class="text-fg-dim block truncate text-xs">{t.subject}</span>
						</span>
						<span class="shrink-0 text-right text-[0.7rem]">
							<span class="block font-600 {st.cls}">{st.text}</span>
							<span class="text-fg-faint">{t.posts} item{t.posts === 1 ? '' : 's'} · {ago(t.lastAt)}</span>
						</span>
					</a>
				</li>
			{/each}
		</ul>
		{#if threads.length > SHOWN}
			<button onclick={() => (showAll = !showAll)} class="text-fg-dim hover:text-fg w-full {pad} border-line/60 border-t py-2 text-left text-xs">
				{showAll ? 'Show fewer' : `Show all ${threads.length}`}
			</button>
		{/if}
	{/if}
</section>
