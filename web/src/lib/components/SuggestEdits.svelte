<script lang="ts">
	// "Suggest an edit" for a page whose wording lives in its own source (the
	// FAQ and Settings pages). Press the button, then click a paragraph: the
	// server finds it in the page's source on GitHub and returns it as simple
	// markup to reword. The suggestion goes to the admins' inbox; an admin can
	// turn it into a pull request (api/edits.go). Paragraphs made by code can't
	// be picked; the member is pointed at Contact us → Suggest a change instead.
	//
	// The page marks the area that can be edited with data-editable; only its
	// plain <p> elements (no class) are offered.
	import { onMount } from 'svelte';
	import { page as pageState } from '$app/state';
	import { auth } from '$lib/auth.svelte';
	import { edits } from '$lib/api';
	import Modal from './Modal.svelte';
	import WordDiff from './WordDiff.svelte';

	let { page }: { page: string } = $props();

	let enabled = $state(false);
	onMount(async () => {
		try {
			const r = await edits.enabled();
			enabled = r.enabled && r.pages.includes(page);
		} catch {
			/* leave it hidden */
		}
	});

	let picking = $state(false);
	$effect(() => {
		if (picking) document.body.setAttribute('data-edit-picking', '');
		else document.body.removeAttribute('data-edit-picking');
		return () => document.body.removeAttribute('data-edit-picking');
	});

	// The open edit.
	let open = $state(false);
	let loading = $state(false);
	let heading = $state('');
	let original = $state('');
	let draft = $state('');
	let why = $state('');
	let credit = $state(true);
	let busy = $state(false);
	let sent = $state(false);
	let error = $state('');
	let notice = $state(''); // a paragraph that can't be edited, shown in the bar

	// Plain text of markup, for the before/after.
	const plain = (m: string) =>
		m
			.replace(/\[([^\]]*)\]\([^)]*\)/g, '$1')
			.replace(/\*\*|`/g, '')
			.replace(/(^|[^\p{L}\p{N}])_|_(?=$|[^\p{L}\p{N}])/gu, '$1');

	function startPicking() {
		notice = '';
		if (!auth.user) {
			open = true; // shows the sign-in prompt
			return;
		}
		picking = !picking;
	}

	async function pick(e: MouseEvent) {
		if (!picking) return;
		const target = e.target as HTMLElement | null;
		// The bar itself (the button, the notice) stays clickable.
		if (target?.closest('[data-suggest-bar]')) return;
		e.preventDefault();
		e.stopPropagation();
		const p = target?.closest('[data-editable] p:not([class])') as HTMLElement | null;
		if (!p) return;
		picking = false;
		loading = true;
		error = '';
		notice = '';
		try {
			const r = await edits.source(auth.csrf, page, p.textContent ?? '');
			heading = r.heading;
			original = r.markup;
			draft = r.markup;
			why = '';
			sent = false;
			open = true;
		} catch (err) {
			notice = err instanceof Error ? err.message : String(err);
		} finally {
			loading = false;
		}
	}
	onMount(() => {
		// Capture, so links inside a paragraph don't navigate while picking.
		document.addEventListener('click', pick, true);
		const esc = (e: KeyboardEvent) => e.key === 'Escape' && (picking = false);
		window.addEventListener('keydown', esc);
		return () => {
			document.removeEventListener('click', pick, true);
			window.removeEventListener('keydown', esc);
		};
	});

	async function send(e: Event) {
		e.preventDefault();
		busy = true;
		error = '';
		try {
			await edits.send(auth.csrf, { page, old: original, new: draft, why, credit });
			sent = true;
		} catch (err) {
			error = err instanceof Error ? err.message : String(err);
		} finally {
			busy = false;
		}
	}

	const signIn = $derived(`/login?next=${encodeURIComponent(pageState.url.pathname)}`);
	const field = 'bg-ink-2 text-fg focus:border-signal border-line w-full rounded-[var(--radius)] border px-3 py-2 text-sm outline-none';
</script>

{#if enabled}
	<div
		data-suggest-bar
		class="border-line/70 text-fg-dim mb-8 flex flex-wrap items-center gap-x-3 gap-y-2 rounded-[var(--radius)] border border-dashed px-4 py-2.5 text-sm {picking
			? 'sticky top-2 z-30 border-signal/60 bg-ink/95 backdrop-blur'
			: ''}"
	>
		{#if picking}
			<span class="text-signal font-600">Click the paragraph you’d like to reword.</span>
			<button onclick={() => (picking = false)} class="ml-auto text-xs hover:text-fg">Cancel</button>
		{:else if loading}
			<span>Finding that paragraph…</span>
		{:else}
			<span>Spotted something wrong, out of date or unclear on this page?</span>
			<button
				onclick={startPicking}
				class="bg-signal/15 text-signal border-signal/40 hover:bg-signal/25 ml-auto rounded-[var(--radius)] border px-3 py-1 text-xs font-600 transition-colors"
				>✎ Suggest an edit</button
			>
		{/if}
		{#if notice}
			<p class="text-amber basis-full text-xs">
				{notice}
				{#if notice.includes('Suggest a change')}<a href="/contact?tab=suggest&page={encodeURIComponent(page)}" class="text-signal hover:underline">Open it</a>{/if}
			</p>
		{/if}
	</div>
{/if}

{#if open}
	<Modal onclose={() => (open = false)} size="2xl">
		<div class="border-line/70 flex items-center gap-3 border-b px-6 py-4">
			<h2 class="font-display text-fg flex-1 text-lg font-700">Suggest an edit</h2>
			<button onclick={() => (open = false)} aria-label="Close" class="text-fg-dim hover:text-fg grid h-8 w-8 place-items-center rounded-full"
				><svg viewBox="0 0 24 24" class="h-4 w-4" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><path d="M6 6l12 12M18 6L6 18" /></svg></button
			>
		</div>
		{#if !auth.user}
			<div class="px-6 py-5">
				<p class="text-fg-dim text-sm leading-relaxed">
					Suggestions come from members, so we can let you know what happens to yours. It’s free.
				</p>
				<a href={signIn} class="bg-signal/15 text-signal border-signal/40 mt-3 inline-block rounded-[var(--radius)] border px-4 py-2 text-sm font-600"
					>Sign in or create an account</a
				>
			</div>
		{:else if sent}
			<div class="px-6 py-5">
				<p class="text-signal text-sm font-600">Thanks, your edit is with the admins.</p>
				<p class="text-fg-dim mt-1 text-sm leading-relaxed">
					If they agree, it becomes a change on the project’s GitHub and we email you the link, then
					again when it’s on the site.
				</p>
				<button onclick={() => (open = false)} class="text-signal mt-3 text-sm hover:underline">Close</button>
			</div>
		{:else}
			<form onsubmit={send} class="flex min-h-0 flex-col">
				<div class="min-h-0 flex-1 space-y-4 overflow-y-auto px-6 py-4">
					{#if heading}<p class="label text-fg-faint">{heading}</p>{/if}
					<label class="block">
						<span class="label normal-case text-fg-dim mb-1.5 block">Your wording</span>
						<textarea bind:value={draft} rows="7" maxlength="4000" class="{field} resize-y leading-relaxed"></textarea>
						<span class="text-fg-faint mt-1 block text-xs"
							>Formatting: <code>**bold**</code> · <code>_italic_</code> · <code>`code`</code> · <code>[link text](/page)</code></span
						>
					</label>
					<div>
						<span class="label normal-case text-fg-dim mb-1.5 block">What changes</span>
						<div class="border-line/60 rounded-[var(--radius)] border px-3 py-2">
							{#if draft.trim() === original.trim()}
								<p class="text-fg-faint text-sm">Nothing yet: change the wording above.</p>
							{:else}
								<WordDiff before={plain(original)} after={plain(draft)} />
							{/if}
						</div>
					</div>
					<label class="block">
						<span class="label normal-case text-fg-dim mb-1.5 block">Why? <span class="text-fg-faint">(optional)</span></span>
						<input bind:value={why} maxlength="2000" placeholder="e.g. the command changed in firmware 1.18" class={field} />
					</label>
					<label class="text-fg-dim flex cursor-pointer items-start gap-2 text-sm">
						<input type="checkbox" bind:checked={credit} class="accent-signal mt-0.5 h-4 w-4 shrink-0" />
						<span>Credit me by name ({auth.user.displayName || 'your display name'}) on GitHub.</span>
					</label>
					{#if error}<p class="text-coral text-sm">{error}</p>{/if}
				</div>
				<div class="border-line/70 flex items-center gap-3 border-t px-6 py-4">
					<span class="text-fg-faint text-xs">The admins review it first. Your email is never published.</span>
					<button
						disabled={busy || draft.trim() === original.trim() || !draft.trim()}
						class="bg-signal/15 text-signal border-signal/40 hover:bg-signal/25 ml-auto rounded-[var(--radius)] border px-4 py-2 text-sm font-600 disabled:opacity-40"
						>{busy ? 'Sending…' : 'Send suggestion'}</button
					>
				</div>
			</form>
		{/if}
	</Modal>
{/if}
