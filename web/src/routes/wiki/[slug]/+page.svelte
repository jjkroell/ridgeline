<!-- One wiki page. ?edit=1 edits (or creates), ?history=1 lists revisions,
     ?rev=N shows an old revision. -->
<script lang="ts">
	import { page } from '$app/state';
	import { goto } from '$app/navigation';
	import PageHeader from '$lib/components/PageHeader.svelte';
	import Seo from '$lib/components/Seo.svelte';
	import Markdown from '$lib/components/community/Markdown.svelte';
	import MdEditor from '$lib/components/community/MdEditor.svelte';
	import { auth } from '$lib/auth.svelte';
	import { confirmer } from '$lib/confirm.svelte';
	import { ago } from '$lib/format';
	import { CommunityError, wiki, type Author, type WikiPage, type WikiRevision } from '$lib/community';

	const slug = $derived(page.params.slug ?? '');
	const editing = $derived(page.url.searchParams.has('edit'));
	const showHistory = $derived(page.url.searchParams.has('history'));
	const revParam = $derived(Number(page.url.searchParams.get('rev') ?? 0));

	let doc = $state<WikiPage | null>(null);
	let missing = $state(false);
	let loading = $state(true);
	let err = $state('');

	let history = $state<WikiRevision[]>([]);
	let oldRev = $state<{ revision: Omit<WikiRevision, 'author'>; html: string; author: Author } | null>(null);

	// Editor state.
	let title = $state('');
	let body = $state('');
	let summary = $state('');
	let baseRev = $state(0);
	let saving = $state(false);
	let saveErr = $state('');

	const canWrite = $derived(auth.loggedIn && !!auth.user?.emailVerified);
	const when = (iso: string) => new Date(iso).toLocaleString('en-CA', { dateStyle: 'medium', timeStyle: 'short' });

	async function load(s: string) {
		loading = true;
		err = '';
		missing = false;
		try {
			doc = await wiki.get(s);
		} catch (e) {
			doc = null;
			if (e instanceof CommunityError && e.status === 404) missing = true;
			else err = e instanceof Error ? e.message : String(e);
		} finally {
			loading = false;
		}
	}
	$effect(() => {
		load(slug);
	});

	// Enter edit mode: start from the current page, or a fresh one.
	$effect(() => {
		if (!editing || loading) return;
		title = doc?.title ?? page.url.searchParams.get('title') ?? slug.replace(/-/g, ' ').replace(/^./, (c) => c.toUpperCase());
		body = doc?.body ?? '';
		baseRev = doc?.rev ?? 0;
		summary = '';
		saveErr = '';
	});
	$effect(() => {
		if (showHistory && !missing) wiki.history(slug).then((r) => (history = r.revisions)).catch(() => (history = []));
	});
	$effect(() => {
		oldRev = null;
		if (revParam > 0) wiki.revision(slug, revParam).then((r) => (oldRev = r)).catch(() => (oldRev = null));
	});

	async function save() {
		saving = true;
		saveErr = '';
		try {
			doc = await wiki.save(auth.csrf, slug, title, body, summary, baseRev);
			missing = false;
			goto(`/wiki/${slug}`);
		} catch (e) {
			saveErr = e instanceof Error ? e.message : String(e);
		} finally {
			saving = false;
		}
	}
	async function revert(rev: number) {
		if (!(await confirmer.ask({ title: `Restore revision ${rev}?`, message: 'It is saved as a new revision; nothing is lost.' }))) return;
		try {
			doc = await wiki.revert(auth.csrf, slug, rev);
			goto(`/wiki/${slug}`);
		} catch (e) {
			err = e instanceof Error ? e.message : String(e);
		}
	}
	async function toggleLock() {
		if (!doc) return;
		await wiki.lock(auth.csrf, slug, !doc.locked);
		await load(slug);
	}
	async function toggleAdminOnly() {
		if (!doc) return;
		const hide = !doc.adminOnly;
		const ok = await confirmer.ask({
			title: hide ? 'Make this page admins-only?' : 'Make this page public?',
			message: hide
				? 'Only admins will see it: it disappears from the wiki index and search for everyone else, and its link shows “not found”.'
				: 'Everyone will be able to read it, including visitors who aren’t signed in, and it will show in the wiki index and search.'
		});
		if (!ok) return;
		await wiki.setAdminOnly(auth.csrf, slug, hide);
		await load(slug);
	}
	async function remove() {
		const ok = await confirmer.ask({
			title: 'Delete this page?',
			message: 'It disappears from the wiki. Its history is kept, and creating a page with the same title brings it back.',
			danger: true
		});
		if (!ok) return;
		await wiki.remove(auth.csrf, slug);
		goto('/wiki');
	}

	const headTitle = $derived(editing ? (doc ? `Editing: ${doc.title}` : 'New page') : (doc?.title ?? slug));
</script>

<Seo
	title={doc ? `${doc.title} — Wiki` : 'Wiki'}
	description={doc ? doc.body.replace(/[#*_`>[\]()]/g, '').slice(0, 155) : 'A page in the mesh wiki.'}
	path={`/wiki/${slug}`}
/>

<PageHeader eyebrow="Wiki" title={headTitle}>
	<a href="/wiki" class="label hover:text-signal transition-colors">← All pages</a>
</PageHeader>

<div class="max-w-4xl px-6 py-6 md:px-10">
	{#if loading}
		<p class="text-fg-faint text-sm">Loading…</p>
	{:else if err}
		<p class="text-coral text-sm">{err}</p>
	{:else if editing}
		{#if !canWrite}
			<p class="text-fg-dim text-sm">
				{#if auth.loggedIn}Confirm your email address to edit the wiki.{:else}<a href="/login" class="text-signal hover:underline">Sign in</a> to edit the wiki.{/if}
			</p>
		{:else if doc && !doc.canEdit}
			<p class="text-fg-dim text-sm">This page is locked — only admins can edit it.</p>
		{:else}
			<div class="space-y-3">
				<input
					bind:value={title}
					maxlength={120}
					placeholder="Page title"
					class="bg-ink-2 text-fg focus:border-signal w-full rounded-[var(--radius)] border border-transparent px-3 py-2 text-lg font-600 outline-none"
				/>
				<MdEditor bind:value={body} rows={22} wiki placeholder="Write the page in Markdown…" />
				<input
					bind:value={summary}
					maxlength={200}
					placeholder="What did you change? (optional, shown in the history)"
					class="bg-ink-2 text-fg focus:border-signal w-full rounded-[var(--radius)] border border-transparent px-3 py-2 text-sm outline-none"
				/>
				{#if saveErr}<p class="text-coral text-sm">{saveErr}</p>{/if}
				<div class="flex items-center gap-3">
					<button
						onclick={save}
						disabled={saving || !title.trim() || !body.trim()}
						class="bg-signal/15 text-signal border-signal/40 hover:bg-signal/25 rounded-[var(--radius)] border px-4 py-1.5 text-sm font-600 disabled:opacity-40"
						>{saving ? 'Saving…' : doc ? 'Save changes' : 'Create page'}</button
					>
					<a href={doc ? `/wiki/${slug}` : '/wiki'} class="text-fg-faint hover:text-fg text-sm">Cancel</a>
				</div>
			</div>
		{/if}
	{:else if missing}
		<div class="panel border-line/60 rounded-[var(--radius)] border px-6 py-5">
			<p class="text-fg-dim">There’s no page called <strong class="text-fg">{slug}</strong> yet.</p>
			{#if canWrite}
				<a href="/wiki/{slug}?edit=1" class="text-signal mt-3 inline-block text-sm font-600 hover:underline">Create it →</a>
			{/if}
		</div>
	{:else if doc && showHistory}
		<h2 class="label mb-3">History · {history.length} revisions</h2>
		<ol class="space-y-2">
			{#each history as r (r.rev)}
				<li class="panel border-line/60 flex flex-wrap items-baseline gap-x-3 gap-y-1 rounded-[var(--radius)] border px-4 py-2.5 text-sm">
					<a href="/wiki/{slug}?rev={r.rev}" class="text-signal font-600">#{r.rev}</a>
					<span class="text-fg">{r.author.name}</span>
					<span class="text-fg-faint text-xs" title={when(r.createdAt)}>{ago(r.createdAt)}</span>
					<span class="text-fg-dim min-w-0 flex-1 truncate">{r.summary || (r.rev === 1 ? 'Created the page' : '')}</span>
					{#if r.rev === doc.rev}
						<span class="text-fg-faint text-xs">current</span>
					{:else if doc.canEdit}
						<button onclick={() => revert(r.rev)} class="text-fg-faint hover:text-signal text-xs">Restore</button>
					{/if}
				</li>
			{/each}
		</ol>
		<a href="/wiki/{slug}" class="text-fg-faint hover:text-fg mt-4 inline-block text-sm">← Back to the page</a>
	{:else if doc}
		{#if revParam > 0}
			<div class="border-amber/40 bg-amber/10 text-fg-dim mb-4 rounded-[var(--radius)] border px-4 py-2.5 text-sm">
				You’re looking at revision {revParam}{oldRev ? ` by ${oldRev.author.name}, ${ago(oldRev.revision.createdAt)}` : ''}.
				<a href="/wiki/{slug}" class="text-signal hover:underline">See the current version</a>
				{#if doc.canEdit && revParam !== doc.rev}· <button onclick={() => revert(revParam)} class="text-signal hover:underline">Restore this one</button>{/if}
			</div>
		{/if}
		{#if doc.adminOnly}
			<div class="border-amber/40 bg-amber/5 text-amber mb-3 rounded-[var(--radius)] border px-4 py-2 text-xs font-600">
				👁 Admins only — this page is hidden from members and visitors.
			</div>
		{/if}
		<article class="panel border-line/60 rounded-[var(--radius)] border px-6 py-5">
			{#if revParam > 0}
				{#if oldRev}<Markdown html={oldRev.html} />{:else}<p class="text-fg-faint text-sm">Loading…</p>{/if}
			{:else}
				<Markdown html={doc.html} />
			{/if}
		</article>
		<div class="text-fg-faint mt-4 flex flex-wrap items-center gap-x-4 gap-y-2 text-xs">
			<span title={when(doc.updatedAt)}>Last edited {ago(doc.updatedAt)} by {doc.updatedByAuthor.name}</span>
			{#if doc.locked}<span title="Only admins can edit this page">🔒 Locked</span>{/if}
			{#if doc.adminOnly}<span class="text-amber font-600" title="Only admins can see this page">👁 Admins only</span>{/if}
			<span class="ml-auto flex gap-4">
				{#if doc.canEdit}<a href="/wiki/{slug}?edit=1" class="text-signal font-600 hover:underline">Edit</a>{/if}
				<a href="/wiki/{slug}?history=1" class="hover:text-fg">History ({doc.rev})</a>
				{#if auth.isAdmin}
					<button onclick={toggleLock} class="hover:text-fg">{doc.locked ? 'Unlock' : 'Lock'}</button>
					<button onclick={toggleAdminOnly} class="hover:text-fg">{doc.adminOnly ? 'Make public' : 'Admins only'}</button>
					<button onclick={remove} class="hover:text-coral">Delete</button>
				{/if}
			</span>
		</div>
		{#if !auth.loggedIn}
			<p class="text-fg-faint mt-2 text-xs"><a href="/login" class="text-signal hover:underline">Sign in</a> to edit this page.</p>
		{/if}
	{/if}
</div>
