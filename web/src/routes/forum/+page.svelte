<script lang="ts">
	import { onMount } from 'svelte';
	import PageHeader from '$lib/components/PageHeader.svelte';
	import Seo from '$lib/components/Seo.svelte';
	import ThreadRow from '$lib/components/community/ThreadRow.svelte';
	import { auth } from '$lib/auth.svelte';
	import { env } from '$lib/env.svelte';
	import { ago } from '$lib/format';
	import { community, forum, type Category, type SearchHit, type Thread } from '$lib/community';

	let cats = $state<Category[]>([]);
	let recent = $state<Thread[]>([]);
	let loading = $state(true);
	let err = $state('');
	let openReports = $state(0);
	let unanswered = $state(0);

	let q = $state('');
	let hits = $state<SearchHit[] | null>(null);
	let timer: ReturnType<typeof setTimeout>;
	function search() {
		clearTimeout(timer);
		if (q.trim().length < 2) return void (hits = null);
		timer = setTimeout(async () => (hits = (await community.search(q)).hits), 250);
	}

	onMount(async () => {
		try {
			const r = await forum.index();
			cats = r.categories;
			recent = r.recent;
			unanswered = r.unansweredContacts ?? 0;
		} catch (e) {
			err = e instanceof Error ? e.message : String(e);
		} finally {
			loading = false;
		}
	});
	$effect(() => {
		if (auth.isAdmin) forum.reports().then((r) => (openReports = r.reports.length)).catch(() => {});
	});
</script>

<Seo title="Forum" description="Discussion about the mesh: repeaters and sites, hardware and firmware, network planning, and help getting started." path="/forum" />

<PageHeader eyebrow="Community" title="Forum" intro="Talk about the mesh: sites, hardware, planning, and help.">
	{#if auth.isAdmin && unanswered > 0}
		<a href="/forum/c/inbox" class="bg-amber/15 text-amber rounded-full px-2.5 py-1 text-xs font-600">{unanswered} unanswered contact{unanswered === 1 ? '' : 's'}</a>
	{/if}
	{#if auth.isAdmin && openReports > 0}
		<a href="/forum/reports" class="bg-amber/15 text-amber rounded-full px-2.5 py-1 text-xs font-600">{openReports} open report{openReports === 1 ? '' : 's'}</a>
	{/if}
</PageHeader>

<div class="grid gap-6 px-6 py-6 md:px-10 xl:grid-cols-[minmax(0,1fr)_24rem]">
	{#if !env.community && env.loaded}
		<p class="text-fg-dim">The forum isn’t enabled on this server.</p>
	{:else if loading}
		<p class="text-fg-faint text-sm">Loading…</p>
	{:else if err}
		<p class="text-coral text-sm">{err}</p>
	{:else}
		<div class="min-w-0 space-y-3">
			<input
				bind:value={q}
				oninput={search}
				type="search"
				placeholder="Search the forum and wiki"
				class="bg-ink-2 text-fg focus:border-signal w-full rounded-[var(--radius)] border border-transparent px-3 py-2 text-sm outline-none"
			/>
			{#if hits}
				{#if !hits.length}<p class="text-fg-faint text-sm">Nothing matches “{q}”.</p>{/if}
				<ul class="space-y-3">
					{#each hits as h (h.kind + (h.slug ?? h.id))}
						<li class="panel border-line/60 rounded-[var(--radius)] border px-4 py-3">
							<a href={h.kind === 'wiki' ? `/wiki/${h.slug}` : `/forum/t/${h.id}`} class="text-fg font-600 hover:text-signal">{h.title}</a>
							<span class="text-fg-faint ml-2 text-xs">{h.kind === 'wiki' ? 'Wiki page' : 'Forum thread'} · {ago(h.when)}</span>
							<p class="text-fg-dim mt-1 text-sm">{h.snippet}</p>
						</li>
					{/each}
				</ul>
			{:else}
				{#each cats as c (c.slug)}
					<a
						href="/forum/c/{c.slug}"
						class="panel border-line/60 hover:border-line-bright flex items-center gap-4 rounded-[var(--radius)] border px-5 py-4 transition-colors"
					>
						<div class="min-w-0 flex-1">
							<p class="text-fg font-700">
								{c.name}
								{#if c.private}
									<span class="text-fg-faint ml-2 text-xs font-400">🔒 admins only</span>
									{#if unanswered}<span class="bg-amber/15 text-amber ml-2 rounded-full px-2 py-0.5 text-xs font-600">{unanswered} unanswered</span>{/if}
								{:else if c.adminOnly}<span class="text-fg-faint ml-2 text-xs font-400">admins post</span>{/if}
							</p>
							<p class="text-fg-dim mt-0.5 text-sm">{c.description}</p>
						</div>
						<div class="text-right text-xs">
							<p class="text-fg-dim font-600">{c.threads} thread{c.threads === 1 ? '' : 's'}</p>
							{#if c.lastPostAt}<p class="text-fg-faint mt-0.5">{ago(c.lastPostAt)}</p>{/if}
						</div>
					</a>
				{/each}
			{/if}
		</div>
		<aside class="panel border-line/60 h-fit rounded-[var(--radius)] border px-4 py-3">
			<h2 class="label mb-1">Recent activity</h2>
			{#if !recent.length}
				<p class="text-fg-faint py-3 text-sm">No posts yet — start the first thread.</p>
			{:else}
				<ul>
					{#each recent as t (t.id)}<ThreadRow {t} showCategory />{/each}
				</ul>
			{/if}
		</aside>
	{/if}
</div>
