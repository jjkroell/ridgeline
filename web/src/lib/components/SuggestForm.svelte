<script lang="ts">
	// Contact us → Suggest a change. Members only: the suggestion goes to the
	// admins' inbox, and an admin decides whether it becomes an issue on the
	// project's GitHub (nothing is published until then, and never their email).
	// ?page=/live-map prefills which page it's about.
	import { page as pageState } from '$app/state';
	import { auth } from '$lib/auth.svelte';
	import { suggestions } from '$lib/api';
	import AccountGate from './AccountGate.svelte';

	let { mobile = false }: { mobile?: boolean } = $props();

	const TITLE_MAX = 120;
	const MAX = 4000;
	let title = $state('');
	let body = $state('');
	let pageRef = $state(pageState.url.searchParams.get('page') ?? '');
	let credit = $state(true);
	let busy = $state(false);
	let sent = $state(false);
	let error = $state('');


	async function submit(e: SubmitEvent) {
		e.preventDefault();
		error = '';
		if (title.trim().length < 3 || !body.trim()) {
			error = 'A short title and a description are both needed.';
			return;
		}
		busy = true;
		try {
			await suggestions.send(auth.csrf, { title, body, page: pageRef, credit });
			sent = true;
			title = '';
			body = '';
		} catch (err) {
			error = err instanceof Error ? err.message : String(err);
		} finally {
			busy = false;
		}
	}

	const GITHUB_NEW_ISSUE = 'https://github.com/jjkroell/ridgeline/issues/new';

	const field =
		'border-line bg-ink-2 text-fg focus:border-signal w-full rounded-[var(--radius)] border px-3 py-2 text-sm outline-none';
</script>

{#if !auth.ready}
	<p class="text-fg-faint text-sm">Loading…</p>
{:else if !auth.user}
	<div class="mb-4">{@render githubLink()}</div>
	<AccountGate {mobile} why="Suggestions come from members, so we can let you know what happens to yours." />
{:else if sent}
	<div class="border-signal/40 bg-signal/10 rounded-[var(--radius)] border px-4 py-3">
		<p class="text-signal text-sm font-600">Thanks, your suggestion is with the admins.</p>
		<p class="text-fg-dim mt-1 text-sm leading-relaxed">
			If they take it up, it goes on the project’s list of changes on GitHub and we email you the link,
			then again when it’s done.
		</p>
		<button type="button" onclick={() => (sent = false)} class="text-signal mt-2 text-xs hover:underline">Suggest something else</button>
	</div>
{:else}
	<form onsubmit={submit} class="flex flex-col gap-4" novalidate>
		{@render githubLink()}
		<label class="block">
			<span class="label normal-case text-fg-dim mb-1.5 flex items-baseline justify-between">
				<span>Title</span><span class="text-fg-faint tnum">{title.length} / {TITLE_MAX}</span>
			</span>
			<input bind:value={title} maxlength={TITLE_MAX} placeholder="e.g. Show battery level on the node list" class={field} />
		</label>
		<label class="block">
			<span class="label normal-case text-fg-dim mb-1.5 block">Which page? <span class="text-fg-faint">(optional)</span></span>
			<input bind:value={pageRef} maxlength="200" placeholder="e.g. Live Map, or paste the page’s address" class={field} />
		</label>
		<label class="block">
			<span class="label normal-case text-fg-dim mb-1.5 flex items-baseline justify-between">
				<span>What would you change, and why?</span><span class="text-fg-faint tnum">{body.length} / {MAX}</span>
			</span>
			<textarea bind:value={body} maxlength={MAX} rows="7" class="{field} min-h-[9rem] resize-y"
				placeholder="What you’d like to see, and what it would help with."></textarea>
		</label>
		<label class="text-fg-dim flex cursor-pointer items-start gap-2 text-sm">
			<input type="checkbox" bind:checked={credit} class="accent-signal mt-0.5 h-4 w-4 shrink-0" />
			<span>Credit me by name ({auth.user.displayName || 'your display name'}) if it goes to GitHub. Untick to be “a Ridgeline member”.</span>
		</label>
		{#if error}<p class="text-coral text-xs">{error}</p>{/if}
		<button
			type="submit"
			disabled={busy}
			class="bg-signal/15 text-signal border-signal/40 hover:bg-signal/25 w-full rounded-[var(--radius)] border px-4 py-2.5 text-sm font-600 transition-colors disabled:opacity-50 sm:w-auto sm:self-end"
		>
			{busy ? 'Sending…' : 'Send suggestion'}
		</button>
		<p class="text-fg-faint text-xs leading-relaxed">
			The admins read every suggestion first. GitHub is public, so only the title, the description,
			the page and (if ticked) your display name go there, never your email.
		</p>
	</form>
{/if}

{#snippet githubLink()}
	<p class="text-fg-faint text-xs leading-relaxed">
		Already on GitHub?
		<a href={GITHUB_NEW_ISSUE} target="_blank" rel="noopener noreferrer" class="text-signal hover:underline">Open an issue directly</a>
		instead. It’s public as soon as you post it.
	</p>
{/snippet}
