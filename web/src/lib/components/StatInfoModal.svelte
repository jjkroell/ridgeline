<script lang="ts">
	// What the Overview's "Packets in the air" and "Session Events" tiles count,
	// and the byte figures under them. Too much to read in a tooltip.
	import Modal from './Modal.svelte';
	import { fmtBytes, fmtNum } from '$lib/format';

	let {
		which,
		count,
		bytes,
		onclose
	}: {
		which: 'air' | 'session';
		/** The tile's current number. */
		count: number;
		/** Bytes per second (air) or bytes this session (session). */
		bytes: number;
		onclose: () => void;
	} = $props();
</script>

{#snippet part(title: string, body: string)}
	<section class="mt-4 first:mt-0">
		<h3 class="text-fg text-sm font-600">{title}</h3>
		<p class="text-fg-dim mt-1 text-sm leading-relaxed">{body}</p>
	</section>
{/snippet}

<Modal {onclose}>
	<div class="border-line/70 flex items-center gap-3 border-b px-5 py-4">
		<div class="min-w-0">
			<div class="label">What this counts</div>
			<h2 class="font-display text-fg text-lg font-700">
				{which === 'air' ? 'Packets in the air' : 'Session Events'}
			</h2>
		</div>
		<button onclick={onclose} class="text-fg-faint hover:text-fg ml-auto p-1 text-xl leading-none" aria-label="Close">×</button>
	</div>
	<div class="min-h-0 flex-1 overflow-y-auto px-5 py-4">
		<div class="border-line/60 mb-4 flex gap-6 rounded-xl border px-4 py-3">
			<div>
				<div class="label">{which === 'air' ? 'Flying now' : 'Reports'}</div>
				<div class="font-display tnum text-fg text-xl font-700">{fmtNum(count)}</div>
			</div>
			<div>
				<div class="label">{which === 'air' ? 'On the air' : 'Sent on the air'}</div>
				<div class="font-display tnum text-fg text-xl font-700">
					{fmtBytes(bytes)}{which === 'air' ? '/s' : ''}
				</div>
			</div>
		</div>

		{#if which === 'air'}
			{@render part(
				'The number',
				'Packets flying on the live map right now, the same number as its "animating now". Every relay is its own flight, so one message passed on by three repeaters counts as several. Only paths that can be placed on the map count, and the live map\'s packet-type filter applies. It drops back to 0 when the mesh goes quiet.'
			)}
			{@render part(
				'Bytes per second',
				'How much is being sent over the air, averaged over the last 30 seconds (or since you opened the page, if that is shorter). Every packet and every relay of it counts once, at its real size, however many observers heard it. Unlike the number above, it includes every kind of packet and packets that can\'t be drawn on the map.'
			)}
			{@render part(
				'Why it is so much more than people send',
				'The mesh floods: each repeater that hears a packet sends the whole thing again, with its path one hop longer. A single 70-byte request relayed by 60 repeaters takes about 4.5 kB of air. Relays no observer heard aren\'t counted, so the real figure is a little higher.'
			)}
		{:else}
			{@render part(
				'The number',
				'Every packet report this browser has received from the live feed since you opened the page. Each observer that hears a packet sends its own report, so one packet can count many times.'
			)}
			{@render part(
				'The size',
				'What was sent over the air while the page was open: every relay of every packet counted once, at its real size, however many observers heard it. It is the running total of the bytes-per-second figure on Packets in the air.'
			)}
			{@render part(
				'When it resets',
				'Both start again from 0 when you reload the page. Only what arrives while the page is open counts, not the history loaded when it opens.'
			)}
		{/if}
	</div>
</Modal>
