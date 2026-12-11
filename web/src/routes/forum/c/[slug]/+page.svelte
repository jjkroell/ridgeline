<script lang="ts">
	import { page } from '$app/state';
	import { goto } from '$app/navigation';
	import PageHeader from '$lib/components/PageHeader.svelte';
	import Seo from '$lib/components/Seo.svelte';
	import ThreadRow from '$lib/components/community/ThreadRow.svelte';
	import MdEditor from '$lib/components/community/MdEditor.svelte';
	import { auth } from '$lib/auth.svelte';
	import { forum, type Category, type Thread } from '$lib/community';

	const slug = $derived(page.params.slug ?? '');
	let cat = $state<Category | null>(null);
	let threads = $state<Thread[]>([]);
	let more = $state(false);
	let pageNo = $state(0);
	let loading = $state(true);
	let err = $state('');

	let composing = $state(false);
	let title = $state('');
	let body = $state('');
	let posting = $state(false);
	let postErr = $state('');

	async function load(s: string, p: number) {
		loading = true;
		err = '';
		try {
			const r = await forum.category(s, p);
			cat = r.category;
			threads = p === 0 ? r.threads : [...threads, ...r.threads];
			more = r.more;
		} catch (e) {
			err = e instanceof Error ? e.message : String(e);
		} finally {
			loading = false;
		}
	}
	$effect(() => {
		pageNo = 0;
		load(slug, 0);
	});

	const canStart = $derived(
		auth.loggedIn && !!auth.user?.emailVerified && !cat?.private && (!cat?.adminOnly || auth.isAdmin)
	);

	async function start() {
		posting = true;
		postErr = '';
		try {
			const t = await forum.newThread(auth.csrf, slug, title, body);
			goto(`/forum/t/${t.id}`);
		} catch (e) {
			postErr = e instanceof Error ? e.message : String(e);
		} finally {
			posting = false;
		}
	}
</script>

<Seo title={cat ? `${cat.name} — Forum` : 'Forum'} description={cat?.description ?? 'Forum category'} path={`/forum/c/${slug}`} />

<PageHeader eyebrow="Forum" title={cat?.name ?? '…'} intro={cat?.description}>
	<a href="/forum" class="label hover:text-signal transition-colors">← Forum</a>
</PageHeader>

<div class="max-w-5xl px-6 py-6 md:px-10">
	{#if err}
		<p class="text-coral text-sm">{err}</p>
	{:else}
		{#if canStart}
			{#if composing}
				<div class="panel border-line/60 mb-5 space-y-3 rounded-[var(--radius)] border px-4 py-4">
					<input
						bind:value={title}
						maxlength={120}
						placeholder="Thread title"
						class="bg-ink-2 text-fg focus:border-signal w-full rounded-[var(--radius)] border border-transparent px-3 py-2 font-600 outline-none"
					/>
					<MdEditor bind:value={body} rows={7} maxlength={8000} placeholder="What do you want to talk about?" />
					{#if postErr}<p class="text-coral text-sm">{postErr}</p>{/if}
					<div class="flex items-center gap-3">
						<button
							onclick={start}
							disabled={posting || title.trim().length < 3 || !body.trim()}
							class="bg-signal/15 text-signal border-signal/40 hover:bg-signal/25 rounded-[var(--radius)] border px-4 py-1.5 text-sm font-600 disabled:opacity-40"
							>{posting ? 'Posting…' : 'Start thread'}</button
						>
						<button onclick={() => (composing = false)} class="text-fg-faint hover:text-fg text-sm">Cancel</button>
					</div>
				</div>
			{:else}
				<button
					onclick={() => (composing = true)}
					class="bg-signal/15 text-signal border-signal/40 hover:bg-signal/25 mb-5 rounded-[var(--radius)] border px-4 py-1.5 text-sm font-600"
					>New thread</button
				>
			{/if}
		{:else if !auth.loggedIn}
			<p class="text-fg-faint mb-5 text-sm"><a href="/login" class="text-signal hover:underline">Sign in</a> to start a thread.</p>
		{:else if cat?.private}
			<p class="text-fg-faint mb-5 text-sm">Each message sent with the Contact us form opens a thread here. Only admins can see them.</p>
		{:else if cat?.adminOnly}
			<p class="text-fg-faint mb-5 text-sm">Only admins start threads here; everyone can reply.</p>
		{/if}

		<div class="panel border-line/60 rounded-[var(--radius)] border px-4">
			{#if !threads.length && !loading}
				<p class="text-fg-faint py-6 text-center text-sm">No threads yet.</p>
			{:else}
				<ul>
					{#each threads as t (t.id)}<ThreadRow {t} />{/each}
				</ul>
			{/if}
		</div>
		{#if more}
			<button onclick={() => load(slug, ++pageNo)} disabled={loading} class="text-signal mt-4 text-sm font-600">Load more</button>
		{/if}
	{/if}
</div>
