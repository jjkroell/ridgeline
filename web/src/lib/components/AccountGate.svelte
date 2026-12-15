<script lang="ts">
	// Shown instead of a members-only form to someone who isn't signed in:
	// Contact us (both tabs) and Suggest an edit. Create an account / Sign in
	// both bring them back to `back` afterwards (after the emailed
	// confirmation, too: see next-path.ts).
	import { page } from '$app/state';

	let {
		why,
		back,
		mobile = false
	}: {
		/** One line on what the account is for here. */
		why: string;
		/** Where to return to; defaults to the current page. */
		back?: string;
		mobile?: boolean;
	} = $props();
	const next = $derived(encodeURIComponent(back ?? page.url.pathname + page.url.search));
	const login = $derived(mobile ? '/m/login' : '/login');
</script>

<div class="border-line/70 rounded-[var(--radius)] border px-5 py-5">
	<div class="flex items-start gap-3">
		<span class="bg-signal/10 text-signal grid h-9 w-9 shrink-0 place-items-center rounded-full" aria-hidden="true">
			<svg viewBox="0 0 24 24" class="h-[18px] w-[18px]" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"
				><rect x="5" y="11" width="14" height="9" rx="2" /><path d="M8 11V8a4 4 0 018 0v3" /></svg
			>
		</span>
		<div class="min-w-0">
			<p class="text-fg font-600">You need an account to use this feature</p>
			<p class="text-fg-dim mt-1 text-sm leading-relaxed">
				{why} It’s free, takes a minute, and also lets you claim your nodes and get alerts.
			</p>
			<div class="mt-4 flex flex-wrap gap-2">
				<a
					href="{login}?mode=register&next={next}"
					class="bg-signal text-ink rounded-[var(--radius)] px-4 py-2 text-sm font-700 transition-[filter] hover:brightness-110"
					>Create an account</a
				>
				<a
					href="{login}?next={next}"
					class="text-signal border-signal/40 hover:bg-signal/10 rounded-[var(--radius)] border px-4 py-2 text-sm font-600 transition-colors"
					>Sign in</a
				>
			</div>
		</div>
	</div>
</div>
