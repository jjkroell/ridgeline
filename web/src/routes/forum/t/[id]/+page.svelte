<script lang="ts">
	import { page } from '$app/state';
	import PageHeader from '$lib/components/PageHeader.svelte';
	import Seo from '$lib/components/Seo.svelte';
	import PostList from '$lib/components/community/PostList.svelte';
	import Composer from '$lib/components/community/Composer.svelte';
	import { auth } from '$lib/auth.svelte';
	import { confirmer } from '$lib/confirm.svelte';
	import { forum, type Post, type ThreadPage } from '$lib/community';

	const id = $derived(Number(page.params.id));
	let data = $state<ThreadPage | null>(null);
	let posts = $state<Post[]>([]);
	let err = $state('');
	let renaming = $state(false);
	let newTitle = $state('');

	async function load() {
		try {
			data = await forum.thread(id);
			posts = data.posts;
			err = '';
		} catch (e) {
			err = e instanceof Error && e.message === '404' ? 'not found' : e instanceof Error ? e.message : String(e);
		}
	}
	$effect(() => {
		id;
		load();
	});

	async function reply(body: string) {
		const p = await forum.reply(auth.csrf, id, body);
		posts = [...posts, p];
		requestAnimationFrame(() => document.getElementById(`post-${p.id}`)?.scrollIntoView({ behavior: 'smooth', block: 'center' }));
	}
	async function mod(flags: { pinned?: boolean; locked?: boolean; hidden?: boolean }) {
		if (flags.hidden && !(await confirmer.ask({ title: 'Hide this thread?', message: 'Only admins will see it. You can un-hide it later.', danger: true })))
			return;
		await forum.mod(auth.csrf, id, flags);
		await load();
	}
	async function rename() {
		try {
			await forum.rename(auth.csrf, id, newTitle);
			renaming = false;
			await load();
		} catch (e) {
			err = e instanceof Error ? e.message : String(e);
		}
	}
	const t = $derived(data?.thread);
</script>

<Seo title={t ? `${t.title} — Forum` : 'Forum'} description={posts[0]?.body.slice(0, 155) ?? 'A forum thread.'} path={`/forum/t/${id}`} />

<PageHeader eyebrow={t?.categoryName ?? 'Forum'} title={t?.title ?? (err ? 'Thread not found' : '…')}>
	{#if t}<a href="/forum/c/{t.category}" class="label hover:text-signal transition-colors">← {t.categoryName}</a>{/if}
</PageHeader>

<div class="max-w-4xl px-6 py-6 md:px-10">
	{#if err}
		<p class="text-fg-dim text-sm">{err === 'not found' ? 'This thread doesn’t exist or was removed.' : err}</p>
		<a href="/forum" class="text-signal mt-3 inline-block text-sm hover:underline">Back to the forum</a>
	{:else if data && t}
		<div class="text-fg-faint mb-4 flex flex-wrap items-center gap-3 text-xs">
			{#if t.pinned}<span class="text-amber">📌 Pinned</span>{/if}
			{#if t.locked}<span>🔒 Locked</span>{/if}
			{#if t.hidden}<span class="text-coral font-600">Hidden from members</span>{/if}
			<span class="ml-auto flex flex-wrap gap-3">
				{#if data.canRename}<button onclick={() => ((renaming = !renaming), (newTitle = t.title))} class="hover:text-fg">Rename</button>{/if}
				{#if auth.isAdmin}
					<button onclick={() => mod({ pinned: !t.pinned })} class="hover:text-fg">{t.pinned ? 'Unpin' : 'Pin'}</button>
					<button onclick={() => mod({ locked: !t.locked })} class="hover:text-fg">{t.locked ? 'Unlock' : 'Lock'}</button>
					<button onclick={() => mod({ hidden: !t.hidden })} class="hover:text-coral">{t.hidden ? 'Un-hide' : 'Hide'}</button>
				{/if}
			</span>
		</div>
		{#if renaming}
			<div class="mb-4 flex gap-2">
				<input
					bind:value={newTitle}
					maxlength={120}
					class="bg-ink-2 text-fg focus:border-signal min-w-0 flex-1 rounded-[var(--radius)] border border-transparent px-3 py-1.5 text-sm outline-none"
				/>
				<button onclick={rename} disabled={newTitle.trim().length < 3} class="text-signal text-sm font-600 disabled:opacity-40">Save</button>
			</div>
		{/if}

		<PostList bind:posts onchanged={load} />

		<div class="mt-6">
			<Composer canReply={data.canReply} locked={t.locked} onsubmit={reply} />
		</div>
	{:else}
		<p class="text-fg-faint text-sm">Loading…</p>
	{/if}
</div>
