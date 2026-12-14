<script lang="ts">
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import PageHeader from '$lib/components/PageHeader.svelte';
	import Seo from '$lib/components/Seo.svelte';
	import { auth } from '$lib/auth.svelte';
	import { env } from '$lib/env.svelte';
	import { ago } from '$lib/format';
	import { community, slugify, wiki, type SearchHit, type WikiSummary } from '$lib/community';

	let pages = $state<WikiSummary[]>([]);
	let loading = $state(true);
	let err = $state('');

	let q = $state('');
	let hits = $state<SearchHit[] | null>(null);
	let newTitle = $state('');

	onMount(async () => {
		try {
			pages = (await wiki.list()).pages;
		} catch (e) {
			err = e instanceof Error ? e.message : String(e);
		} finally {
			loading = false;
		}
	});

	let searchTimer: ReturnType<typeof setTimeout>;
	function search() {
		clearTimeout(searchTimer);
		if (q.trim().length < 2) {
			hits = null;
			return;
		}
		searchTimer = setTimeout(async () => {
			hits = (await community.search(q)).hits;
		}, 250);
	}

	function create(e: Event) {
		e.preventDefault();
		const slug = slugify(newTitle);
		if (!slug) return;
		goto(`/wiki/${slug}?edit=1&title=${encodeURIComponent(newTitle.trim())}`);
	}
	const canCreate = $derived(auth.loggedIn && !!auth.user?.emailVerified);

	let sort = $state<'recent' | 'az'>('recent');
	// A page called Home, when there is one, is pinned first as the place to start.
	const sorted = $derived(
		[...pages].sort((a, b) => {
			if (a.slug === 'home' || b.slug === 'home') return a.slug === 'home' ? -1 : 1;
			return sort === 'az' ? a.title.localeCompare(b.title) : b.updatedAt.localeCompare(a.updatedAt);
		})
	);
</script>

<Seo title="Wiki" description="The mesh's shared notes: getting started, radio settings, repeater sites and hardware, written by its members." path="/wiki" />

<PageHeader eyebrow="Community" title="Wiki" intro="Shared notes about the mesh, written and kept up to date by its members." />

<div class="space-y-5 px-6 py-6 md:px-10">
	<div class="flex flex-wrap items-center gap-3">
		<input
			bind:value={q}
			oninput={search}
			type="search"
			placeholder="Search the wiki and forum"
			class="bg-ink-2 text-fg focus:border-signal min-w-[14rem] flex-1 rounded-[var(--radius)] border border-transparent px-3 py-2 text-sm outline-none"
		/>
		{#if canCreate}
			<form onsubmit={create} class="flex w-full gap-2 sm:w-auto">
				<input
					bind:value={newTitle}
					maxlength={120}
					placeholder="New page title"
					class="bg-ink-2 text-fg focus:border-signal min-w-0 flex-1 rounded-[var(--radius)] border border-transparent px-3 py-2 text-sm outline-none sm:w-64"
				/>
				<button
					disabled={!slugify(newTitle)}
					class="bg-signal/15 text-signal border-signal/40 hover:bg-signal/25 rounded-[var(--radius)] border px-3 text-sm font-600 disabled:opacity-40"
					>Create page</button
				>
			</form>
		{:else if !auth.loggedIn && env.loaded}
			<p class="text-fg-faint text-xs"><a href="/login" class="text-signal hover:underline">Sign in</a> to write pages.</p>
		{/if}
	</div>

	{#if !env.community && env.loaded}
		<p class="text-fg-dim">The wiki isn’t enabled on this server.</p>
	{:else if loading}
		<p class="text-fg-faint text-sm">Loading…</p>
	{:else if err}
		<p class="text-coral text-sm">{err}</p>
	{:else if hits}
		<section>
			<div class="mb-3 flex items-baseline gap-3">
				<h2 class="label">Search results</h2>
				<button onclick={() => ((q = ''), (hits = null))} class="text-fg-faint hover:text-fg text-xs">Clear</button>
			</div>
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
		</section>
	{:else}
		<section>
			<div class="mb-3 flex items-baseline gap-3">
				<h2 class="label">Pages · {pages.length}</h2>
				{#if pages.length > 1}
					<div class="text-xs">
						<button onclick={() => (sort = 'recent')} class={sort === 'recent' ? 'text-fg font-600' : 'text-fg-faint hover:text-fg'}>Recently edited</button>
						<span class="text-fg-faint mx-1">·</span>
						<button onclick={() => (sort = 'az')} class={sort === 'az' ? 'text-fg font-600' : 'text-fg-faint hover:text-fg'}>A–Z</button>
					</div>
				{/if}
			</div>
			{#if !pages.length}
				<p class="text-fg-faint text-sm">No pages yet{canCreate ? ' — give the first one a title above.' : '.'}</p>
			{:else}
				<ul class="panel border-line/60 divide-line/60 divide-y rounded-[var(--radius)] border">
					{#each sorted as p (p.slug)}
						<li>
							<a href="/wiki/{p.slug}" class="hover:bg-ink-2/60 flex flex-wrap items-center gap-x-4 gap-y-1 px-5 py-3.5 transition-colors">
								<span class="min-w-0 flex-1">
									<span class="text-fg font-600">{p.title}</span>
									{#if p.slug === 'home'}<span class="bg-signal/15 text-signal ml-2 rounded-full px-2 py-0.5 text-[0.65rem] font-600">Start here</span>{/if}
									{#if p.adminOnly}<span class="bg-amber/15 text-amber ml-2 rounded-full px-2 py-0.5 text-[0.65rem] font-600" title="Only admins can see this page">Admins only</span>{/if}
									{#if p.locked}<span class="text-fg-faint ml-2 text-xs" title="Only admins can edit">🔒 locked</span>{/if}
								</span>
								<span class="text-fg-faint shrink-0 text-xs">Edited {ago(p.updatedAt)} by {p.updatedByAuthor.name}</span>
							</a>
						</li>
					{/each}
				</ul>
			{/if}
		</section>
		<p class="text-fg-faint text-xs leading-relaxed">
			Anyone with a confirmed account can write and edit pages, and every edit is kept so mistakes are easy to undo.
			Link to a node with <code class="bg-ink-2 rounded px-1">[[node:0E4CC2]]</code> and to another page with
			<code class="bg-ink-2 rounded px-1">[[Page title]]</code>.
		</p>
	{/if}
</div>
