<script lang="ts">
	// One Contact us conversation, admins only: their message, notes among the
	// admins, our emailed replies and their emailed answers, oldest first. One
	// admin answers with "Reply via email"; the reply is kept here so the others
	// see what was sent. The sender's email address never reaches the browser.
	import { page } from '$app/state';
	import { goto } from '$app/navigation';
	import PageHeader from '$lib/components/PageHeader.svelte';
	import Seo from '$lib/components/Seo.svelte';
	import ContactReplyPanel from '$lib/components/ContactReplyPanel.svelte';
	import Modal from '$lib/components/Modal.svelte';
	import WordDiff from '$lib/components/WordDiff.svelte';
	import { adminContact, type ContactPost, type ContactThread } from '$lib/api';
	import { ago } from '$lib/format';
	import { auth } from '$lib/auth.svelte';
	import { confirmer } from '$lib/confirm.svelte';

	$effect(() => {
		if (auth.ready && !auth.isAdmin) goto('/');
	});

	const id = $derived(Number(page.params.id));
	let thread = $state<ContactThread | null>(null);
	let posts = $state<ContactPost[]>([]);
	let canEmail = $state(false);
	let repliesReturn = $state(false);
	let githubRepo = $state('');
	let err = $state('');

	async function load() {
		try {
			const r = await adminContact.get(id);
			thread = r.thread;
			posts = r.posts;
			canEmail = r.canEmail;
			repliesReturn = r.repliesReturn;
			githubRepo = r.github ?? '';
			err = '';
		} catch (e) {
			err = e instanceof Error && e.message.endsWith('404') ? 'not found' : e instanceof Error ? e.message : String(e);
		}
	}
	$effect(() => {
		if (auth.ready && auth.isAdmin) {
			id;
			load();
		}
	});

	const original = $derived(posts.find((p) => p.kind === 'message')?.body ?? '');
	const fullDate = (iso: string) => new Date(iso).toLocaleString();

	// Internal note.
	let note = $state('');
	let noting = $state(false);
	let noteErr = $state('');
	async function addNote(e: Event) {
		e.preventDefault();
		noting = true;
		noteErr = '';
		try {
			const p = await adminContact.note(auth.csrf, id, note);
			posts = [...posts, p];
			note = '';
		} catch (e) {
			noteErr = e instanceof Error ? e.message : String(e);
		} finally {
			noting = false;
		}
	}

	// Reply via email.
	let answer = $state('');
	let emailOpen = $state(false);
	let sending = $state(false);
	let sendErr = $state('');
	async function sendReply() {
		const ok = await confirmer.ask({
			title: `Email this to ${thread?.name || 'the sender'}?`,
			message: 'It is sent from the site, signed with your display name, and kept here for the other admins.',
			confirmLabel: 'Send email'
		});
		if (!ok) return;
		sending = true;
		sendErr = '';
		try {
			await adminContact.reply(auth.csrf, id, answer);
			answer = '';
			emailOpen = false;
			await load();
		} catch (e) {
			sendErr = e instanceof Error ? e.message : String(e);
		} finally {
			sending = false;
		}
	}

	// Send a suggestion to GitHub: the admin can tidy the title and description
	// first; the server adds the footer (page, who) shown under them.
	let ghOpen = $state(false);
	let ghTitle = $state('');
	let ghBody = $state('');
	let ghBusy = $state(false);
	let ghErr = $state('');
	const isEdit = $derived(thread?.kind === 'edit');
	// Markup → the text a reader sees, for the before/after.
	const plain = (m: string) =>
		m
			.replace(/\[([^\]]*)\]\([^)]*\)/g, '$1')
			.replace(/\*\*|`/g, '')
			.replace(/(^|[^\p{L}\p{N}])_|_(?=$|[^\p{L}\p{N}])/gu, '$1');
	function openGitHub() {
		ghTitle = isEdit ? 'Suggested edit: ' + (thread?.subject ?? '').replace(/^Edit: /, '') : (thread?.subject ?? '');
		ghBody = isEdit ? (thread?.editNew ?? '') : original;
		ghErr = '';
		ghOpen = true;
	}
	async function sendGitHub(e: Event) {
		e.preventDefault();
		ghBusy = true;
		ghErr = '';
		try {
			await adminContact.toGitHub(auth.csrf, id, ghTitle, ghBody);
			ghOpen = false;
			await load();
		} catch (e) {
			ghErr = e instanceof Error ? e.message : String(e);
		} finally {
			ghBusy = false;
		}
	}
	const ghStatus = (t: ContactThread) =>
		t.ghState === 'closed'
			? ({ completed: 'closed as done', not_planned: 'closed as not planned', duplicate: 'closed as a duplicate', deleted: 'deleted or moved on GitHub' } as Record<string, string>)[
					t.ghReason ?? ''
				] ?? 'closed'
			: 'open';

	async function setWaiting(waiting: boolean) {
		try {
			await adminContact.setWaiting(auth.csrf, id, waiting);
			await load();
		} catch (e) {
			err = e instanceof Error ? e.message : String(e);
		}
	}
	let closing = $state(false);
	async function setClosed(closed: boolean) {
		closing = true;
		try {
			await adminContact.setClosed(auth.csrf, id, closed);
			await load();
		} catch (e) {
			err = e instanceof Error ? e.message : String(e);
		} finally {
			closing = false;
		}
	}
	async function remove() {
		const ok = await confirmer.ask({
			title: 'Delete this conversation?',
			message: 'Their message, every note and every reply are removed for all admins. This cannot be undone.',
			confirmLabel: 'Delete',
			danger: true
		});
		if (!ok) return;
		try {
			await adminContact.remove(auth.csrf, id);
			goto('/admin');
		} catch (e) {
			err = e instanceof Error ? e.message : String(e);
		}
	}

	const kindLabel: Record<ContactPost['kind'], string> = {
		message: 'Their message',
		note: 'Note · admins only, not sent',
		reply: '✉ Emailed to them',
		inbound: '✉ Their email reply',
		github: 'GitHub',
		closed: 'Closed',
		reopened: 'Reopened'
	};
	const kindStyle: Record<ContactPost['kind'], string> = {
		message: 'border-amber/40 bg-amber/5',
		note: 'border-line/60',
		reply: 'border-signal/40 bg-signal/5',
		inbound: 'border-amber/40 bg-amber/5',
		github: 'border-violet/40 bg-violet/5',
		closed: '',
		reopened: ''
	};
</script>

<Seo title="Contact message — Admin" description="A Contact us message (admins only)." path={`/admin/contact/${id}`} />

<PageHeader eyebrow={thread?.kind === 'suggestion' ? 'Admin · Suggestion' : thread?.kind === 'edit' ? 'Admin · Suggested edit' : 'Admin · Contact messages'} title={thread?.subject || (err ? 'Message not found' : '…')}>
	<a href="/admin" class="label hover:text-signal transition-colors">← Admin</a>
</PageHeader>

<div class="max-w-4xl px-6 py-6 md:px-10">
	{#if !auth.ready || (auth.isAdmin && !thread && !err)}
		<p class="text-fg-faint text-sm">Loading…</p>
	{:else if !auth.isAdmin}
		<p class="text-fg-faint text-sm">Admin access only. Redirecting…</p>
	{:else if err && !thread}
		<p class="text-fg-dim text-sm">{err === 'not found' ? 'This message doesn’t exist or was deleted.' : err}</p>
		<a href="/admin" class="text-signal mt-3 inline-block text-sm hover:underline">Back to the admin console</a>
	{:else if thread}
		{@const t = thread}
		<div class="border-amber/40 bg-amber/5 mb-5 flex flex-wrap items-center gap-x-4 gap-y-2 rounded-[var(--radius)] border px-4 py-3 text-sm">
			<span class="text-fg font-600">{t.name || 'No name given'}</span>
			{#if t.userId}
				<span class="bg-signal/15 text-signal rounded-full px-2 py-0.5 text-[0.65rem] font-600" title="Sent while signed in"
					>Member · {t.userName}</span
				>
			{:else}
				<span class="text-fg-faint text-[0.65rem]">not signed in</span>
			{/if}
			<!-- No address or mailto link: answers go out through "Reply via email"
			     so they're kept here for the other admins. -->
			<span class="text-fg-faint text-xs" title={fullDate(t.createdAt)}>sent {ago(t.createdAt)}</span>
			<span class="ml-auto text-xs font-600 {t.closedAt ? 'text-fg-faint' : t.waiting ? 'text-amber' : 'text-signal'}" title={t.closedAt ? fullDate(t.closedAt) : undefined}>
				{t.closedAt
					? `Closed ${ago(t.closedAt)}`
					: t.waiting
					? t.lastInboundAt && t.replies
						? `They replied ${ago(t.lastInboundAt)} · waiting on us`
						: 'Not answered yet'
					: t.replies
						? `Answered${t.replies > 1 ? ` (${t.replies} replies)` : ''} · ${ago(t.repliedAt)}`
						: 'Marked handled'}
			</span>
			{#if canEmail}
				<button
					onclick={() => (emailOpen = true)}
					class="bg-signal text-ink rounded-[var(--radius)] px-3 py-1 text-xs font-700"
					title="Write an answer that is emailed to the sender and kept here"
					>✉ Reply via email{answer.trim() && !emailOpen ? ' (draft)' : ''}</button
				>
			{:else}
				<span class="text-fg-faint text-xs" title="Email isn’t set up on this server">Email replies unavailable</span>
			{/if}
		</div>

		{#if t.kind === 'suggestion' || t.kind === 'edit'}
			<div class="border-violet/40 bg-violet/5 mb-5 rounded-[var(--radius)] border px-4 py-3 text-sm">
				<div class="flex flex-wrap items-center gap-x-4 gap-y-2">
					<span class="bg-violet/15 text-violet rounded-full px-2 py-0.5 text-[0.65rem] font-600">{isEdit ? 'Suggested edit' : 'Suggestion'}</span>
					<span class="text-fg-dim text-xs"
						>Page: {#if isEdit && t.page}<a href={t.page} target="_blank" rel="noopener" class="text-fg hover:text-signal">{t.page} ↗</a>{:else}<span class="text-fg"
								>{t.page || 'not given'}</span
							>{/if}</span
					>
					<span class="text-fg-dim text-xs">{t.credit ? `Credit as ${t.name || 'their display name'}` : 'Not to be named on GitHub'}</span>
					<span class="ml-auto">
						{#if t.ghIssue}
							<a href={t.ghUrl} target="_blank" rel="noopener" class="text-violet text-xs font-600 hover:underline"
								>{isEdit ? 'Pull request' : 'Issue'} #{t.ghIssue} · {isEdit
									? t.ghState === 'closed'
										? t.ghReason === 'completed'
											? 'merged'
											: 'closed without merging'
										: 'open'
									: ghStatus(t)} ↗</a
							>
						{:else if githubRepo}
							<button onclick={openGitHub} class="bg-violet text-ink rounded-[var(--radius)] px-3 py-1 text-xs font-700"
								>{isEdit ? 'Open pull request' : 'Send to GitHub'}</button
							>
						{:else}
							<span class="text-fg-faint text-xs" title="Add a GitHub token and repository to the server settings">GitHub isn’t connected on this server</span>
						{/if}
					</span>
				</div>
				{#if isEdit && t.editOld && t.editNew}
					<div class="border-line/60 bg-ink-2/40 mt-3 rounded-[var(--radius)] border px-3 py-2">
						<WordDiff before={plain(t.editOld)} after={plain(t.editNew)} />
					</div>
				{/if}
				{#if t.ghIssue}
					<p class="text-fg-faint mt-2 text-xs">
						Checked hourly. When it’s {isEdit ? 'merged' : 'closed as done'}, {t.name || 'the member'} gets an email saying it shipped.
					</p>
				{/if}
			</div>
		{/if}

		{#if err}<p class="text-coral mb-3 text-sm">{err}</p>{/if}

		<ol class="space-y-3">
			{#each posts as p (p.id)}
				{#if p.kind === 'closed' || p.kind === 'reopened'}
					<!-- A status change: one quiet line, not a card. -->
					<li class="text-fg-faint flex items-center gap-2 px-1 text-xs">
						<span class="bg-line/70 h-px flex-1"></span>
						<span><span class="font-600 {p.kind === 'closed' ? 'text-fg-dim' : 'text-amber'}">{kindLabel[p.kind]}</span> by {p.author || (p.kind === 'reopened' ? 'their email' : 'an admin')}
							· <span title={fullDate(p.createdAt)}>{ago(p.createdAt)}</span></span
						>
						<span class="bg-line/70 h-px flex-1"></span>
					</li>
				{:else}
				<li class="rounded-[var(--radius)] border px-4 py-3 {kindStyle[p.kind]}">
					<div class="mb-1.5 flex flex-wrap items-baseline gap-x-3 text-xs">
						<span class="font-600 {p.kind === 'reply' ? 'text-signal' : p.kind === 'note' ? 'text-fg-dim' : p.kind === 'github' ? 'text-violet' : 'text-amber'}"
							>{p.kind === 'message' && isEdit ? 'Their reason' : kindLabel[p.kind]}</span
						>
						<span class="text-fg-dim"
							>{p.kind === 'github' ? p.author || 'checked automatically' : p.kind === 'note' || p.kind === 'reply' ? p.author || 'an admin' : t.name || 'the sender'}</span
						>
						<span class="text-fg-faint ml-auto" title={fullDate(p.createdAt)}>{ago(p.createdAt)}</span>
					</div>
					<p class="text-fg text-sm leading-relaxed break-words whitespace-pre-wrap">{p.body}</p>
				</li>
				{/if}
			{/each}
		</ol>

		<form onsubmit={addNote} class="mt-6">
			<h3 class="label mb-2">Note · admins only, not sent</h3>
			<textarea
				bind:value={note}
				rows={3}
				maxlength={10000}
				placeholder="Discuss with the other admins: who's answering, what you found…"
				class="bg-ink-2 text-fg focus:border-signal w-full rounded-[var(--radius)] border border-transparent px-3 py-2 text-sm outline-none"
			></textarea>
			{#if noteErr}<p class="text-coral mt-1 text-sm">{noteErr}</p>{/if}
			<div class="mt-2 flex flex-wrap items-center gap-3">
				<button
					disabled={noting || !note.trim()}
					class="bg-signal/15 text-signal border-signal/40 hover:bg-signal/25 rounded-[var(--radius)] border px-3 py-1.5 text-sm font-600 disabled:opacity-40"
					>{noting ? 'Adding…' : 'Add note'}</button
				>
				<span class="text-fg-faint ml-auto flex flex-wrap items-center gap-4 text-xs">
					{#if t.closedAt}
						<button type="button" disabled={closing} onclick={() => setClosed(false)} class="text-signal hover:text-fg font-600">Reopen</button>
					{:else}
						<button
							type="button"
							disabled={closing}
							onclick={() => setClosed(true)}
							class="border-line text-fg-dim hover:text-fg hover:border-fg-faint rounded-[var(--radius)] border px-2.5 py-1 font-600"
							title="Finished: set it aside at the bottom of the inbox. It reopens if they email back."
							>Close conversation</button
						>
					{/if}
					{#if t.closedAt}
						<!-- closed: Reopen above is the way back -->
					{:else if t.waiting}
						<button type="button" onclick={() => setWaiting(false)} class="hover:text-fg" title="Nothing more to do: answered another way, or spam"
							>Mark handled</button
						>
					{:else}
						<button type="button" onclick={() => setWaiting(true)} class="hover:text-fg">Mark waiting on us</button>
					{/if}
					<button type="button" onclick={remove} class="hover:text-coral">Delete</button>
				</span>
			</div>
		</form>

		<ContactReplyPanel
			bind:open={emailOpen}
			bind:draft={answer}
			toName={t.name}
			{original}
			{repliesReturn}
			{sending}
			error={sendErr}
			onsend={sendReply}
		/>

		{#if ghOpen}
			<Modal onclose={() => (ghOpen = false)} size="2xl">
				<form onsubmit={sendGitHub} class="flex min-h-0 flex-col">
					<div class="border-line/70 flex items-center gap-3 border-b px-6 py-4">
						<h2 class="font-display text-fg flex-1 text-lg font-700">{isEdit ? 'Open a pull request' : 'Send to GitHub'}</h2>
						<span class="text-fg-faint font-mono text-xs">{githubRepo}</span>
					</div>
					<div class="min-h-0 flex-1 space-y-4 overflow-y-auto px-6 py-4">
						<p class="text-fg-dim text-sm leading-relaxed">
							{#if isEdit}
								This puts the new wording into that one paragraph of the page’s source on a new branch and
								opens a public pull request labelled “suggestion”. You can adjust the wording first. Nothing
								changes on the site until the pull request is merged and deployed.
							{:else}
								This opens a public issue with the “suggestion” label. Tidy the wording if you like: fix
								typos, remove anything personal.
							{/if}
							{t.name || 'The member'} is emailed the link.
						</p>
						<label class="block">
							<span class="label normal-case text-fg-dim mb-1.5 block">Title</span>
							<input bind:value={ghTitle} maxlength="200" class="bg-ink-2 text-fg focus:border-signal border-line w-full rounded-[var(--radius)] border px-3 py-2 text-sm outline-none" />
						</label>
						<label class="block">
							<span class="label normal-case text-fg-dim mb-1.5 block">{isEdit ? 'New wording' : 'Description'}</span>
							<textarea bind:value={ghBody} rows={isEdit ? 6 : 9} maxlength="10000" class="bg-ink-2 text-fg focus:border-signal border-line w-full resize-y rounded-[var(--radius)] border px-3 py-2 font-mono text-sm outline-none"></textarea>
						</label>
						{#if isEdit && t.editOld}
							<div class="border-line/60 rounded-[var(--radius)] border px-3 py-2">
								<WordDiff before={plain(t.editOld)} after={plain(ghBody)} />
							</div>
						{/if}
						<div class="border-line/60 text-fg-faint rounded-[var(--radius)] border border-dashed px-3 py-2 text-xs leading-relaxed">
							{isEdit ? 'The pull request also shows their reason, the before and after, and:' : 'Added at the end:'}<br />
							{#if t.page}<b>Page:</b> {t.page}<br />{/if}
							<i>Suggested by {t.credit && t.name ? t.name : 'a Ridgeline member'} through Ridgeline’s Contact us page, and sent here by an admin.</i>
							<br />@names are not linked, so nobody on GitHub is pinged.
						</div>
						{#if ghErr}<p class="text-coral text-sm">{ghErr}</p>{/if}
					</div>
					<div class="border-line/70 flex justify-end gap-3 border-t px-6 py-4">
						<button type="button" onclick={() => (ghOpen = false)} class="text-fg-dim hover:text-fg px-3 py-2 text-sm">Cancel</button>
						<button
							disabled={ghBusy || !ghTitle.trim() || !ghBody.trim()}
							class="bg-violet text-ink rounded-[var(--radius)] px-4 py-2 text-sm font-700 disabled:opacity-40"
							>{ghBusy ? 'Opening…' : isEdit ? 'Open the pull request' : 'Open the issue'}</button
						>
					</div>
				</form>
			</Modal>
		{/if}
	{/if}
</div>
