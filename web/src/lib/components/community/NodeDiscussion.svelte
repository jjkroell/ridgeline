<!-- A node's discussion thread (one per node, created by its first post). The
     node's verified owner can remove posts here, like a moderator. -->
<script lang="ts">
	import { auth } from '$lib/auth.svelte';
	import { forum, type Post, type ThreadPage } from '$lib/community';
	import PostList from './PostList.svelte';
	import Composer from './Composer.svelte';

	interface Props {
		pubkey: string;
	}
	let { pubkey }: Props = $props();

	let data = $state<ThreadPage | null>(null);
	let posts = $state<Post[]>([]);
	let err = $state('');

	async function load() {
		try {
			data = await forum.node(pubkey);
			posts = data.posts;
		} catch (e) {
			err = e instanceof Error ? e.message : String(e);
		}
	}
	$effect(() => {
		pubkey;
		load();
	});

	async function post(body: string) {
		const p = await forum.postToNode(auth.csrf, pubkey, body);
		if (!data?.thread) await load();
		else posts = [...posts, p];
	}
	const visible = $derived(posts.filter((p) => !p.hidden).length);
</script>

<section id="discussion" class="panel scroll-mt-6">
	<div class="border-line/70 flex items-center gap-2.5 border-b px-5 py-3">
		<h3 data-caps class="font-display text-fg text-sm font-700 tracking-wide uppercase">Discussion</h3>
		<span class="label ml-auto tnum">{visible}</span>
	</div>
	<div class="px-5 py-4">
		{#if err}
			<p class="text-coral text-sm">{err}</p>
		{:else if !data}
			<p class="text-fg-faint text-sm">Loading…</p>
		{:else}
			{#if posts.length}
				<PostList bind:posts onchanged={load} />
			{:else}
				<p class="text-fg-faint mb-1 text-sm">
					No discussion yet. Ask about this node, report it down, or share what you know about the site.
				</p>
			{/if}
			<div class="mt-4">
				<Composer
					canReply={data.canReply}
					locked={!!data.thread?.locked}
					label="Post"
					placeholder="Say something about this node…"
					onsubmit={post}
				/>
			</div>
		{/if}
	</div>
</section>
