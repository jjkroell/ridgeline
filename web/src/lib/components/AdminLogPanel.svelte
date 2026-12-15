<script lang="ts">
	// Admin activity log: every change an admin made (switches, members,
	// blocks, purges, contact conversations…), who and when, newest first.
	// Shared by /admin and /m/admin like the Email log; `compact` switches to
	// the mobile card chrome.
	import { auth } from '$lib/auth.svelte';
	import { adminLog, type AdminLogEntry } from '$lib/api';
	import { ago } from '$lib/format';

	let { compact = false }: { compact?: boolean } = $props();

	// Collapsed by default and remembered per browser, like the Email log.
	const OPEN_KEY = 'ridgeline-admin-activity-log-open';
	let open = $state(false);
	$effect(() => {
		if (typeof localStorage === 'undefined') return;
		try {
			open = localStorage.getItem(OPEN_KEY) === '1';
		} catch {
			/* storage blocked: stay collapsed */
		}
	});
	function toggle() {
		open = !open;
		try {
			localStorage.setItem(OPEN_KEY, open ? '1' : '0');
		} catch {
			/* not remembered, still toggles */
		}
	}

	const shell = $derived(
		compact ? 'border-line/60 bg-panel mb-3 rounded-2xl border overflow-hidden' : 'panel rise mt-6 overflow-hidden'
	);
	const head = $derived(compact ? 'px-4 py-3' : 'px-5 py-3.5');
	const pad = $derived(compact ? 'px-4' : 'px-5');

	let q = $state('');
	let entries = $state<AdminLogEntry[]>([]);
	let more = $state(false);
	let loading = $state(false);
	let error = $state('');
	let loaded = $state(false);
	let expanded = $state<number | null>(null);

	async function load(append = false) {
		if (!auth.isAdmin) return;
		loading = true;
		error = '';
		try {
			const before = append ? entries[entries.length - 1]?.id : undefined;
			const r = await adminLog.list({ q: q.trim(), before });
			entries = append ? [...entries, ...r.entries] : r.entries;
			more = r.more;
			loaded = true;
		} catch (e) {
			error = String((e as Error).message ?? e);
		} finally {
			loading = false;
		}
	}

	// Fetch on first open, not on page load.
	$effect(() => {
		if (open && auth.isAdmin && !loaded && !loading) load();
	});

	let searchTimer: ReturnType<typeof setTimeout> | undefined;
	function onSearch() {
		clearTimeout(searchTimer);
		searchTimer = setTimeout(() => load(), 300);
	}

	/** "Fri Oct 30, 10:51 PM" in the viewer's own zone. */
	function when(iso: string): string {
		const d = new Date(iso);
		if (Number.isNaN(d.getTime())) return iso;
		return d.toLocaleString(undefined, { weekday: 'short', month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' });
	}

	// The #sos switch and anything that deletes stand out.
	function tone(e: AdminLogEntry): string {
		if (/#sos emergency switch OFF|^Deleted|^Purged|^Blocked/.test(e.summary)) return 'text-coral';
		if (/#sos/.test(e.summary)) return 'text-amber';
		return 'text-fg';
	}
</script>

<section class={shell}>
	<div class="border-line/70 flex items-center gap-2.5 {open ? 'border-b' : ''} {head}">
		<button onclick={toggle} aria-expanded={open} class="hover:text-signal -m-1 flex min-w-0 flex-1 items-center gap-2.5 p-1 text-left transition-colors">
			<span class="text-fg-faint inline-block shrink-0 text-[0.7rem] transition-transform duration-150" style="transform: rotate({open ? 90 : 0}deg)">▶</span>
			<h2 class="font-display text-fg font-700 tracking-wide {compact ? 'text-xs' : 'text-sm'}">ADMIN ACTIVITY LOG</h2>
			{#if loaded}
				<span class="label normal-case text-fg-faint">{entries.length}{more ? '+' : ''} shown</span>
			{/if}
		</button>
		{#if open}
			<button onclick={() => load()} class="label hover:text-signal shrink-0 transition-colors" disabled={loading}>{loading ? 'Loading…' : 'Refresh'}</button>
		{/if}
	</div>
	{#if open}
		<div class="border-line/60 flex flex-wrap items-center gap-2 border-b py-3 {pad}">
			<p class="text-fg-dim min-w-0 flex-1 text-xs">Every change made in the admin console: who, when and what. Message text is never logged.</p>
			<input
				type="search"
				bind:value={q}
				oninput={onSearch}
				placeholder="Search admin or action"
				aria-label="Search the admin log"
				class="border-line bg-ink-2 text-fg placeholder:text-fg-faint focus:border-signal min-w-0 flex-1 rounded-[var(--radius)] border px-3 py-1.5 text-sm outline-none sm:max-w-64"
			/>
		</div>
		{#if error}
			<div class="text-coral py-3 text-xs {pad}">{error}</div>
		{/if}
		<div class="divide-line/60 divide-y">
			{#each entries as e (e.id)}
				<div class="py-2.5 {pad}">
					<div class="flex flex-wrap items-baseline gap-x-3 gap-y-0.5">
						<span class="text-fg-dim w-40 shrink-0 text-xs tabular-nums" title={new Date(e.at).toLocaleString()}
							>{when(e.at)} <span class="text-fg-faint">· {ago(e.at)}</span></span
						>
						<span class="bg-line/60 text-fg-dim shrink-0 rounded-full px-2 py-0.5 text-[0.62rem] font-600">{e.actor}</span>
						<span class="min-w-0 flex-1 text-sm {tone(e)}">{e.summary}</span>
						{#if e.detail}
							<button onclick={() => (expanded = expanded === e.id ? null : e.id)} class="text-fg-faint hover:text-fg shrink-0 text-xs"
								>{expanded === e.id ? 'Hide details' : 'Details'}</button
							>
						{/if}
					</div>
					{#if expanded === e.id}
						<div class="text-fg-faint mt-1 font-mono text-[0.68rem] break-words">
							<div>{e.action}</div>
							<div>{e.detail}</div>
						</div>
					{/if}
				</div>
			{/each}
			{#if loaded && entries.length === 0 && !loading}
				<div class="text-fg-faint py-6 text-center text-sm {pad}">
					{q.trim() ? 'Nothing matches.' : 'No admin changes yet. The log started on Dec 15, 2026.'}
				</div>
			{/if}
		</div>
		{#if more}
			<div class="border-line/60 border-t py-2.5 text-center {pad}">
				<button onclick={() => load(true)} disabled={loading} class="label hover:text-signal transition-colors">{loading ? 'Loading…' : 'Load older'}</button>
			</div>
		{/if}
	{/if}
</section>
