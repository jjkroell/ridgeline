<!--
  "Reply via email" for a Contact us conversation. A floating panel rather than
  a full-screen modal: no backdrop, the conversation stays visible and
  scrollable behind it, so you can read the notes while writing the answer.
  The draft survives closing the panel (it lives in the parent).
-->
<script lang="ts">
	import { tick } from 'svelte';

	interface Props {
		open: boolean;
		draft: string;
		toName: string;
		original: string;
		/** Their emailed answer comes back into the conversation (inbound email is set up). */
		repliesReturn: boolean;
		sending: boolean;
		error: string;
		onsend: () => void;
	}
	let { open = $bindable(), draft = $bindable(), toName, original, repliesReturn, sending, error, onsend }: Props = $props();

	let panel = $state<HTMLDivElement>();
	$effect(() => {
		if (open) tick().then(() => panel?.querySelector('textarea')?.focus());
	});
	function onkeydown(e: KeyboardEvent) {
		if (e.key === 'Escape' && open && !sending) open = false;
	}
</script>

<svelte:window {onkeydown} />

{#if open}
	<div
		bind:this={panel}
		role="dialog"
		aria-modal="false"
		aria-label="Reply via email"
		class="panel border-signal/50 fixed right-4 bottom-4 z-40 flex max-h-[calc(100vh-2rem)] w-[min(34rem,calc(100vw-2rem))] flex-col rounded-[var(--radius)] border shadow-2xl"
	>
		<div class="border-line/70 flex items-center gap-2 border-b px-4 py-2.5">
			<span class="text-signal text-sm font-700">✉ Reply via email</span>
			<button
				onclick={() => (open = false)}
				disabled={sending}
				class="text-fg-faint hover:text-fg ml-auto px-1 text-lg leading-none"
				aria-label="Close (your draft is kept)"
				title="Close — your draft is kept">×</button
			>
		</div>
		<div class="space-y-3 overflow-y-auto px-4 py-3">
			<p class="text-fg-dim text-xs">To <span class="text-fg font-600">{toName || 'the sender'}</span></p>
			<details class="text-fg-faint text-xs">
				<summary class="hover:text-fg cursor-pointer">Their message</summary>
				<blockquote class="border-line mt-1.5 max-h-32 overflow-y-auto border-l-2 pl-3 whitespace-pre-wrap">{original}</blockquote>
			</details>
			<textarea
				bind:value={draft}
				rows={8}
				maxlength={8000}
				placeholder="Your answer…"
				class="bg-ink-2 text-fg focus:border-signal w-full rounded-[var(--radius)] border border-transparent px-3 py-2 text-sm leading-relaxed outline-none"
			></textarea>
			{#if error}<p class="text-coral text-sm">{error}</p>{/if}
			<p class="text-fg-faint text-xs">
				Sent as plain text, signed with your display name, with their message quoted. A copy is kept here for the other admins;
				{repliesReturn ? 'their answer comes back into this conversation.' : 'their answer goes to the contact mailbox.'}
			</p>
		</div>
		<div class="border-line/70 flex items-center justify-end gap-3 border-t px-4 py-2.5">
			<button onclick={() => (open = false)} disabled={sending} class="text-fg-faint hover:text-fg text-sm">Close</button>
			<button
				onclick={onsend}
				disabled={sending || !draft.trim()}
				class="bg-signal text-ink rounded-[var(--radius)] px-4 py-1.5 text-sm font-700 disabled:opacity-40"
				>{sending ? 'Sending…' : 'Send email'}</button
			>
		</div>
	</div>
{/if}
