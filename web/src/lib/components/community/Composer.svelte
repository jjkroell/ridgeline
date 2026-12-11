<!-- "Add a reply" box, or the reason you can't post. -->
<script lang="ts">
	import { auth } from '$lib/auth.svelte';
	import MdEditor from './MdEditor.svelte';

	interface Props {
		canReply: boolean;
		locked?: boolean;
		label?: string;
		placeholder?: string;
		onsubmit: (body: string) => Promise<void>;
	}
	let { canReply, locked = false, label = 'Reply', placeholder = 'Write a reply…', onsubmit }: Props = $props();

	let body = $state('');
	let busy = $state(false);
	let err = $state('');

	async function submit() {
		busy = true;
		err = '';
		try {
			await onsubmit(body);
			body = '';
		} catch (e) {
			err = e instanceof Error ? e.message : String(e);
		} finally {
			busy = false;
		}
	}
</script>

{#if !auth.loggedIn}
	<p class="text-fg-dim text-sm"><a href="/login" class="text-signal hover:underline">Sign in</a> to join the discussion.</p>
{:else if !auth.user?.emailVerified}
	<p class="text-fg-dim text-sm">Confirm your email address to post. <a href="/account" class="text-signal hover:underline">Account</a></p>
{:else if locked && !canReply}
	<p class="text-fg-faint text-sm">This thread is locked.</p>
{:else if canReply}
	<MdEditor bind:value={body} rows={4} maxlength={8000} {placeholder} />
	{#if err}<p class="text-coral mt-2 text-sm">{err}</p>{/if}
	<div class="mt-2 flex justify-end">
		<button
			onclick={submit}
			disabled={busy || !body.trim()}
			class="bg-signal/15 text-signal border-signal/40 hover:bg-signal/25 rounded-[var(--radius)] border px-4 py-1.5 text-sm font-600 transition-colors disabled:opacity-40"
			>{busy ? 'Posting…' : label}</button
		>
	</div>
{/if}
