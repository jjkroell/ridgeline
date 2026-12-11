<!-- Admin queue: posts members have reported. -->
<script lang="ts">
	import PageHeader from '$lib/components/PageHeader.svelte';
	import { auth } from '$lib/auth.svelte';
	import { ago } from '$lib/format';
	import { forum, type Report } from '$lib/community';

	let reports = $state<Report[]>([]);
	let loading = $state(true);
	let err = $state('');

	async function load() {
		try {
			reports = (await forum.reports()).reports;
		} catch (e) {
			err = e instanceof Error ? e.message : String(e);
		} finally {
			loading = false;
		}
	}
	$effect(() => {
		if (auth.isAdmin) load();
	});

	async function act(r: Report, remove: boolean) {
		if (remove && !r.postHidden) await forum.remove(auth.csrf, r.postId);
		await forum.resolve(auth.csrf, r.id);
		await load();
	}
</script>

<PageHeader eyebrow="Forum · Admin" title="Reported posts">
	<a href="/forum" class="label hover:text-signal transition-colors">← Forum</a>
</PageHeader>

<div class="max-w-4xl px-6 py-6 md:px-10">
	{#if !auth.isAdmin}
		<p class="text-fg-dim text-sm">Admins only.</p>
	{:else if loading}
		<p class="text-fg-faint text-sm">Loading…</p>
	{:else if err}
		<p class="text-coral text-sm">{err}</p>
	{:else if !reports.length}
		<p class="text-fg-faint text-sm">Nothing reported. 🎉</p>
	{:else}
		<ul class="space-y-3">
			{#each reports as r (r.id)}
				<li class="panel border-line/60 rounded-[var(--radius)] border px-4 py-3.5">
					<p class="text-fg-faint text-xs">
						<span class="text-amber font-600">{r.reporter.name}</span> reported a post by
						<span class="text-fg">{r.poster.name}</span> in
						<a href="/forum/t/{r.threadId}#post-{r.postId}" class="text-signal hover:underline">{r.thread}</a> · {ago(r.createdAt)}
					</p>
					<p class="text-fg mt-1.5 text-sm">“{r.reason}”</p>
					<blockquote class="border-line text-fg-dim mt-2 border-l-2 pl-3 text-sm whitespace-pre-wrap">{r.postBody}</blockquote>
					<div class="mt-3 flex gap-4 text-xs">
						{#if r.postHidden}
							<span class="text-fg-faint">Already removed</span>
						{:else}
							<button onclick={() => act(r, true)} class="text-coral font-600">Remove post</button>
						{/if}
						<button onclick={() => act(r, false)} class="text-fg-faint hover:text-fg">{r.postHidden ? 'Close report' : 'Keep post, close report'}</button>
					</div>
				</li>
			{/each}
		</ul>
	{/if}
</div>
