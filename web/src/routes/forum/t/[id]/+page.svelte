<script lang="ts">
	import { page } from '$app/state';
	import PageHeader from '$lib/components/PageHeader.svelte';
	import Seo from '$lib/components/Seo.svelte';
	import PostList from '$lib/components/community/PostList.svelte';
	import Composer from '$lib/components/community/Composer.svelte';
	import MdEditor from '$lib/components/community/MdEditor.svelte';
	import { ago } from '$lib/format';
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

	// Contact inbox: one answer to the visitor, by email, kept in the thread.
	let answer = $state('');
	let sending = $state(false);
	let sendErr = $state('');
	async function replySender() {
		const c = data?.contact;
		if (!c) return;
		const ok = await confirmer.ask({
			title: `Email this to ${c.email}?`,
			message: 'It is sent from the site, signed with your display name, and copied into this thread for the other admins.'
		});
		if (!ok) return;
		sending = true;
		sendErr = '';
		try {
			const p = await forum.replySender(auth.csrf, id, answer);
			answer = '';
			posts = [...posts, p];
			await load();
		} catch (e) {
			sendErr = e instanceof Error ? e.message : String(e);
		} finally {
			sending = false;
		}
	}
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

		{#if data.contact}
			{@const c = data.contact}
			<div class="border-amber/40 bg-amber/5 mb-4 flex flex-wrap items-center gap-x-4 gap-y-1 rounded-[var(--radius)] border px-4 py-3 text-sm">
				<span class="text-fg font-600">{c.name || 'No name given'}</span>
				{#if c.userId}
					<span class="bg-signal/15 text-signal rounded-full px-2 py-0.5 text-[0.65rem] font-600" title="Sent while signed in"
						>Member · {posts[0]?.author.name}</span
					>
				{:else}
					<span class="text-fg-faint text-[0.65rem]">not signed in</span>
				{/if}
				<!-- No address or mailto link here: answers go out through "Reply to
				     sender" so they're kept in the thread for the other admins. -->
				<span class="text-fg-faint text-xs">sent {ago(c.createdAt)} from the contact form</span>
				<span class="ml-auto text-xs font-600 {c.replies ? 'text-signal' : 'text-amber'}">
					{c.replies ? `Answered${c.replies > 1 ? ` (${c.replies} replies)` : ''} · ${ago(c.repliedAt)}` : 'Not answered yet'}
				</span>
			</div>
		{/if}

		<PostList bind:posts contactEmail={data.contact?.email} onchanged={load} />

		{#if data.contact}
			<div class="mt-6 grid gap-5 lg:grid-cols-2">
				<div>
					<h3 class="label mb-2">Internal note · admins only, not sent</h3>
					<Composer canReply={data.canReply} locked={t.locked} label="Add note" placeholder="Discuss with the other admins…" onsubmit={reply} />
				</div>
				<div>
					<h3 class="label text-signal mb-2">Reply to sender · emails {data.contact.email}</h3>
					{#if data.canReplySender}
						<MdEditor bind:value={answer} rows={4} maxlength={8000} placeholder="Your answer to {data.contact.name || 'them'}…" />
						{#if sendErr}<p class="text-coral mt-2 text-sm">{sendErr}</p>{/if}
						<div class="mt-2 flex items-center justify-end gap-3">
							<span class="text-fg-faint text-xs">Their reply goes to the contact mailbox.</span>
							<button
								onclick={replySender}
								disabled={sending || !answer.trim()}
								class="bg-signal text-ink rounded-[var(--radius)] px-4 py-1.5 text-sm font-700 disabled:opacity-40"
								>{sending ? 'Sending…' : 'Send email'}</button
							>
						</div>
					{:else}
						<p class="text-fg-faint text-sm">Email isn’t set up on this server, so replies can’t be sent.</p>
					{/if}
				</div>
			</div>
		{:else}
			<div class="mt-6">
				<Composer canReply={data.canReply} locked={t.locked} onsubmit={reply} />
			</div>
		{/if}
	{:else}
		<p class="text-fg-faint text-sm">Loading…</p>
	{/if}
</div>
