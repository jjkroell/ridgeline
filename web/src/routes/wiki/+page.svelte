<script lang="ts">
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import PageHeader from '$lib/components/PageHeader.svelte';
	import Seo from '$lib/components/Seo.svelte';
	import Markdown from '$lib/components/community/Markdown.svelte';
	import { auth } from '$lib/auth.svelte';
	import { env } from '$lib/env.svelte';
	import { ago } from '$lib/format';
	import { community, slugify, wiki, type SearchHit, type WikiPage, type WikiSummary } from '$lib/community';

	let pages = $state<WikiSummary[]>([]);
	let home = $state<WikiPage | null>(null);
	let loading = $state(true);
	let err = $state('');

	let q = $state('');
	let hits = $state<SearchHit[] | null>(null);
	let newTitle = $state('');

	onMount(async () => {
		try {
			pages = (await wiki.list()).pages;
			if (pages.some((p) => p.slug === 'home')) home = await wiki.get('home');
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
</script>

<Seo title="Wiki" description="The mesh's shared notes: getting started, radio settings, repeater sites and hardware, written by its members." path="/wiki" />

<PageHeader eyebrow="Community" title="Wiki" intro="Shared notes about the mesh, written and kept up to date by its members." />

<div class="grid gap-6 px-6 py-6 md:px-10 lg:grid-cols-[minmax(0,1fr)_18rem]">
	<div class="min-w-0">
		{#if !env.community && env.loaded}
			<p class="text-fg-dim">The wiki isn’t enabled on this server.</p>
		{:else if loading}
			<p class="text-fg-faint text-sm">Loading…</p>
		{:else if err}
			<p class="text-coral text-sm">{err}</p>
		{:else if hits}
			<h2 class="label mb-3">Search results</h2>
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
		{:else if home}
			<article class="panel border-line/60 rounded-[var(--radius)] border px-6 py-5">
				<Markdown html={home.html} />
				<p class="text-fg-faint mt-6 text-xs">
					<a href="/wiki/home" class="hover:text-fg">Home</a> · last edited {ago(home.updatedAt)} by {home.updatedByAuthor.name}
				</p>
			</article>
		{:else}
			<div class="panel border-line/60 rounded-[var(--radius)] border px-6 py-5">
				<h2 class="text-fg mb-2 font-700">Welcome to the wiki</h2>
				<p class="text-fg-dim text-sm leading-relaxed">
					Anyone with a confirmed account can write and edit pages. Every edit is kept, so mistakes are easy to undo.
					A page called <a href="/wiki/home?edit=1&title=Home" class="text-signal hover:underline">Home</a> shows here when it exists.
				</p>
				<p class="text-fg-dim mt-3 text-sm leading-relaxed">
					Link to a node with <code class="bg-ink-2 rounded px-1">[[node:0E4CC2]]</code> (the start of its public key) and to
					another page with <code class="bg-ink-2 rounded px-1">[[Page title]]</code>.
				</p>
			</div>
		{/if}
	</div>

	<aside class="space-y-5">
		<input
			bind:value={q}
			oninput={search}
			type="search"
			placeholder="Search the wiki and forum"
			class="bg-ink-2 text-fg focus:border-signal w-full rounded-[var(--radius)] border border-transparent px-3 py-2 text-sm outline-none"
		/>
		{#if canCreate}
			<form onsubmit={create} class="flex gap-2">
				<input
					bind:value={newTitle}
					maxlength={120}
					placeholder="New page title"
					class="bg-ink-2 text-fg focus:border-signal min-w-0 flex-1 rounded-[var(--radius)] border border-transparent px-3 py-2 text-sm outline-none"
				/>
				<button
					disabled={!slugify(newTitle)}
					class="bg-signal/15 text-signal border-signal/40 hover:bg-signal/25 rounded-[var(--radius)] border px-3 text-sm font-600 disabled:opacity-40"
					>Create</button
				>
			</form>
		{:else if !auth.loggedIn}
			<p class="text-fg-faint text-xs"><a href="/login" class="text-signal hover:underline">Sign in</a> to write pages.</p>
		{/if}
		<div>
			<h2 class="label mb-2">All pages · {pages.length}</h2>
			<ul class="space-y-1.5 text-sm">
				{#each [...pages].sort((a, b) => a.title.localeCompare(b.title)) as p (p.slug)}
					<li class="flex items-baseline gap-2">
						<a href="/wiki/{p.slug}" class="text-fg-dim hover:text-signal truncate">{p.title}</a>
						{#if p.locked}<span class="text-fg-faint text-[0.65rem]" title="Only admins can edit">🔒</span>{/if}
						{#if p.adminOnly}<span class="bg-amber/15 text-amber rounded-full px-1.5 py-0.5 text-[0.6rem] font-600" title="Only admins can see this page">Admins only</span>{/if}
						<span class="text-fg-faint ml-auto shrink-0 text-[0.68rem]">{ago(p.updatedAt)}</span>
					</li>
				{/each}
			</ul>
		</div>
	</aside>
</div>
