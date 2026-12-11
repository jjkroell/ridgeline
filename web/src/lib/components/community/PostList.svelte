<!-- A thread's posts with their actions: edit/delete your own, report others,
     moderators remove (admins also restore). Used by forum threads and node
     discussions. -->
<script lang="ts">
	import { auth } from '$lib/auth.svelte';
	import { confirmer } from '$lib/confirm.svelte';
	import { forum, type Post } from '$lib/community';
	import { ago } from '$lib/format';
	import Markdown from './Markdown.svelte';
	import MdEditor from './MdEditor.svelte';

	interface Props {
		posts: Post[];
		/** Contact inbox: the sender's address, to label emailed replies. */
		contactEmail?: string;
		/** Called after a change that needs the thread reloaded. */
		onchanged?: () => void;
	}
	let { posts = $bindable(), contactEmail, onchanged }: Props = $props();

	let editing = $state<number | null>(null);
	let editBody = $state('');
	let reporting = $state<number | null>(null);
	let reportReason = $state('');
	let reported = $state<Set<number>>(new Set());
	let busy = $state(false);
	let err = $state('');

	const when = (iso: string) => new Date(iso).toLocaleString('en-CA', { dateStyle: 'medium', timeStyle: 'short' });

	async function run(fn: () => Promise<unknown>) {
		busy = true;
		err = '';
		try {
			await fn();
		} catch (e) {
			err = e instanceof Error ? e.message : String(e);
		} finally {
			busy = false;
		}
	}

	function startEdit(p: Post) {
		editing = p.id;
		editBody = p.body;
		reporting = null;
	}
	const saveEdit = (p: Post) =>
		run(async () => {
			const np = await forum.edit(auth.csrf, p.id, editBody);
			posts = posts.map((x) => (x.id === p.id ? { ...x, ...np, mine: x.mine, canHide: x.canHide } : x));
			editing = null;
		});

	async function remove(p: Post) {
		const own = p.mine;
		const ok = await confirmer.ask({
			title: own ? 'Delete your post?' : 'Remove this post?',
			message: own
				? 'It will show as "deleted by its author". This can’t be undone by you.'
				: 'It will show as "removed by a moderator". Admins can restore it.',
			danger: true
		});
		if (ok) await run(async () => (await forum.remove(auth.csrf, p.id), onchanged?.()));
	}
	const restore = (p: Post) => run(async () => (await forum.restore(auth.csrf, p.id), onchanged?.()));
	const sendReport = (p: Post) =>
		run(async () => {
			await forum.report(auth.csrf, p.id, reportReason);
			reported = new Set([...reported, p.id]);
			reporting = null;
			reportReason = '';
		});
</script>

{#if err}<p class="text-coral mb-3 text-sm">{err}</p>{/if}

<ol class="space-y-3">
	{#each posts as p, i (p.id)}
		<li
			id="post-{p.id}"
			class="panel rounded-[var(--radius)] border px-4 py-3.5 {p.kind === 'reply'
				? 'border-signal/50'
				: p.kind === 'contact' || p.kind === 'inbound'
					? 'border-amber/40'
					: 'border-line/60'}"
		>
			<div class="mb-2 flex flex-wrap items-center gap-x-2 gap-y-1 text-xs">
				<span
					class="bg-signal/15 text-signal flex h-6 w-6 shrink-0 items-center justify-center rounded-full text-[0.7rem] font-700"
					>{p.author.name.charAt(0).toUpperCase()}</span
				>
				<span class="text-fg font-600">{p.author.name}</span>
				{#if p.author.admin}<span class="bg-amber/15 text-amber rounded-full px-1.5 py-0.5 text-[0.6rem] font-600">Admin</span>{/if}
				<a href="#post-{p.id}" class="text-fg-faint hover:text-fg" title={when(p.createdAt)}>{ago(p.createdAt)}</a>
				{#if p.editedAt}<span class="text-fg-faint" title="Edited {when(p.editedAt)}">· edited</span>{/if}
				{#if p.kind === 'contact'}
					<span class="bg-amber/15 text-amber rounded-full px-2 py-0.5 text-[0.62rem] font-600">Contact form</span>
				{:else if p.kind === 'inbound'}
					<span class="bg-amber/15 text-amber rounded-full px-2 py-0.5 text-[0.62rem] font-600">✉ Their email reply</span>
				{:else if p.kind === 'reply'}
					<span class="bg-signal/15 text-signal rounded-full px-2 py-0.5 text-[0.62rem] font-600"
						>✉ Emailed to {contactEmail ?? 'the sender'}</span
					>
				{:else if contactEmail}
					<span class="text-fg-faint">· internal note</span>
				{:else if i === 0 && posts.length > 1}<span class="text-fg-faint">· original post</span>{/if}
			</div>

			{#if p.hidden && !p.body}
				<p class="text-fg-faint text-sm italic">
					{p.hidden === 'author' ? 'Deleted by its author.' : 'Removed by a moderator.'}
				</p>
			{:else if editing === p.id}
				<MdEditor bind:value={editBody} rows={5} maxlength={8000} />
				<div class="mt-2 flex gap-3 text-xs">
					<button onclick={() => saveEdit(p)} disabled={busy || !editBody.trim()} class="text-signal font-600 disabled:opacity-40"
						>Save</button
					>
					<button onclick={() => (editing = null)} class="text-fg-faint hover:text-fg">Cancel</button>
				</div>
			{:else}
				{#if p.hidden}
					<p class="text-amber mb-2 text-xs font-600">
						{p.hidden === 'author' ? 'Deleted by its author' : 'Removed by a moderator'} — only admins see this text.
					</p>
				{/if}
				<div class:opacity-60={!!p.hidden}><Markdown html={p.html ?? ''} compact /></div>
				{#if auth.loggedIn}
					<div class="mt-2.5 flex flex-wrap gap-3 text-xs">
						{#if p.mine && !p.hidden}
							<button onclick={() => startEdit(p)} class="text-fg-faint hover:text-fg">Edit</button>
						{/if}
						{#if p.canHide}
							<button onclick={() => remove(p)} class="text-fg-faint hover:text-coral">{p.mine ? 'Delete' : 'Remove'}</button>
						{/if}
						{#if p.hidden && auth.isAdmin}
							<button onclick={() => restore(p)} class="text-fg-faint hover:text-signal">Restore</button>
						{/if}
						{#if !p.mine && !p.hidden && !p.kind}
							{#if reported.has(p.id)}
								<span class="text-fg-faint">Reported — thanks</span>
							{:else}
								<button
									onclick={() => ((reporting = reporting === p.id ? null : p.id), (reportReason = ''))}
									class="text-fg-faint hover:text-amber">Report</button
								>
							{/if}
						{/if}
					</div>
					{#if reporting === p.id}
						<div class="mt-2 flex flex-wrap items-center gap-2">
							<input
								bind:value={reportReason}
								maxlength={500}
								placeholder="What’s wrong with this post? (spam, abuse, unsafe advice…)"
								class="bg-ink-2 text-fg focus:border-signal min-w-0 flex-1 rounded-[var(--radius)] border border-transparent px-3 py-1.5 text-sm outline-none"
							/>
							<button
								onclick={() => sendReport(p)}
								disabled={busy || !reportReason.trim()}
								class="text-amber text-xs font-600 disabled:opacity-40">Send to admins</button
							>
						</div>
					{/if}
				{/if}
			{/if}
		</li>
	{/each}
</ol>
