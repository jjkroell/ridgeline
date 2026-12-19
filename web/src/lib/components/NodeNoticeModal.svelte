<script lang="ts">
	// The explanation behind a map notice (lib/notice-map.ts): what the node is
	// doing, what it probably means, what the owner can check. Written for
	// whoever taps the node, not for admins: plain words, the numbers as
	// evidence. Admins also get "Take the marker off". Mounted once in the root
	// layout; self-guards on nodeNotices.open.
	import Modal from './Modal.svelte';
	import { nodeNotices, confirmMarkerChange } from '$lib/node-notices.svelte';
	import { notices as noticesApi, claims } from '$lib/api';
	import { confirmer } from '$lib/confirm.svelte';
	import { auth } from '$lib/auth.svelte';
	import { ago } from '$lib/format';
	import { copyText } from '$lib/mobile/context-menu.svelte';

	// Load this account's hidden markers whenever who is signed in changes
	// (this component is always mounted, so it's the one place that sees it).
	$effect(() => {
		void auth.user?.id;
		nodeNotices.loadHides();
	});

	const n = $derived(nodeNotices.open);
	const r = $derived(n?.repeat);
	const mobile = $derived(typeof location !== 'undefined' && location.pathname.startsWith('/m/'));
	const mine = $derived(!!n && auth.ownsNode(n.publicKey));
	const nodeUrl = $derived(n && typeof location !== 'undefined' ? `${location.origin}/nodes/${n.publicKey}` : '');

	function spanH(): number {
		if (!r) return 0;
		return Math.max(1 / 60, (Date.parse(r.lastSeen) - Date.parse(r.firstSeen)) / 3.6e6);
	}
	function fmtSpan(h: number): string {
		return h < 1 ? `${Math.round(h * 60)} minutes` : `${h < 10 ? h.toFixed(1) : Math.round(h)} hours`;
	}
	function when(iso: string): string {
		const d = new Date(iso);
		return d.toLocaleString(undefined, { weekday: 'short', month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' });
	}

	let busy = $state(false);
	let err = $state('');
	async function hide() {
		if (!n) return;
		busy = true;
		err = '';
		try {
			await nodeNotices.setHidden(n.publicKey, true);
			nodeNotices.close();
		} catch (e) {
			err = String((e as Error).message ?? e);
		} finally {
			busy = false;
		}
	}

	async function takeOff() {
		if (!n) return;
		busy = true;
		err = '';
		try {
			// Ownership is public (the node page shows it); asked now so the
			// confirmation can say whether the owner will be emailed.
			const owned = await claims.status(n.publicKey).then((c) => !!c.owner, () => true);
			if (!(await confirmMarkerChange({ name: n.name, on: false, claimed: owned, active: !!r?.active }))) return;
			await noticesApi.set(auth.csrf, { pubkey: n.publicKey, on: false, name: n.name });
			await nodeNotices.load();
			nodeNotices.close();
		} catch (e) {
			err = String((e as Error).message ?? e);
		} finally {
			busy = false;
		}
	}
</script>

{#if n}
	<!-- Escape belongs to the confirmation while it's open, not to this. -->
	<Modal onclose={() => nodeNotices.close()} closeOnEscape={!confirmer.state.open}>
		<div class="border-line/70 flex items-center gap-3 border-b px-6 py-4">
			<span class="inline-block h-2.5 w-2.5 shrink-0 rounded-full" style="background:#ff9f0a"></span>
			<div class="min-w-0">
				<h2 class="font-display text-fg truncate text-lg font-700">{n.name}</h2>
				<div class="text-xs font-600" style="color:#ff9f0a">
					{r?.active ? 'Sending the same advert over and over' : r ? 'Was sending the same advert over and over' : 'Was repeating its advert'}
				</div>
			</div>
			<button onclick={() => nodeNotices.close()} class="text-fg-faint hover:text-fg ml-auto text-xl leading-none" aria-label="Close">✕</button>
		</div>

		<div class="text-fg-dim min-h-0 flex-1 space-y-4 overflow-y-auto px-6 py-5 text-sm">
			{#if mine}
				<p class="rounded-[var(--radius)] border px-3 py-2 text-xs" style="border-color:#ff9f0a66;background:#ff9f0a14">
					<span class="text-fg font-600">This is your node.</span> The checks below are where to start.
				</p>
			{/if}
			{#if r}
				<p>
					This {n.role === 'Repeater' ? 'repeater' : 'node'} has sent the exact same advert
					<span class="text-fg font-600">{r.transmissions.toLocaleString()} times</span> in the last
					{fmtSpan(spanH())}: about {Math.round(r.transmissions / spanH())} an hour, and up to {r.maxPerHour} in its worst hour.
					{#if r.active}
						It's still doing it (last heard {ago(r.lastSeen)} ago).
					{:else}
						It stopped {ago(r.lastSeen)} ago, for now.
					{/if}
					A node normally sends a fresh advert on average once every day or two.
				</p>

				<div>
					<h3 class="text-fg mb-1 text-xs font-700 tracking-wide uppercase" data-caps>What it probably means</h3>
					{#if r.clockUnset}
						<p>
							Every copy carries the same time, <span class="text-fg">{r.advertAt ? new Date(r.advertAt).toLocaleDateString(undefined, { day: 'numeric', month: 'long', year: 'numeric' }) : 'a date long past'}</span>,
							which is what a node's clock reads just after it starts up, before it learns the real time. So the node is
							most likely <span class="text-fg">restarting over and over</span> and announcing itself each time it boots.
							While it's stuck like that it spends most of its time starting up, so it probably isn't relaying much for anyone.
						</p>
					{:else}
						<p>
							The node keeps re-sending one advert instead of making a new one. That points to a firmware fault or a
							node stuck retrying.
						</p>
					{/if}
				</div>

				<div>
					<h3 class="text-fg mb-1 text-xs font-700 tracking-wide uppercase" data-caps>Why nobody noticed</h3>
					<p>
						The copies are byte-for-byte identical, so other repeaters drop them as duplicates and they don't spread.
						Most tools do the same, so the node can look normal everywhere else. Each copy still takes airtime near the node.
					</p>
				</div>

				{#if !mine}
					<div>
						<h3 class="text-fg mb-1 text-xs font-700 tracking-wide uppercase" data-caps>Know who runs it?</h3>
						<p>
							Please get in touch with them and let them know. They may have no idea: from their end the node can
							look fine, and it may be hard to reach. Send them the link to this node's page, which shows the
							details and what to check.
							<button
								type="button"
								onclick={() => copyText(nodeUrl, 'Link')}
								class="text-signal hover:underline">Copy the link</button
							>
						</p>
					</div>
				{/if}

				<div>
					<h3 class="text-fg mb-1 text-xs font-700 tracking-wide uppercase" data-caps>{mine ? 'What to check' : 'If this is your node'}</h3>
					<ul class="list-disc space-y-0.5 pl-5">
						{#if r.clockUnset}
							<li>Check the power first: battery voltage, the solar panel and charger, and connections. A battery that sags when the radio transmits can reset the board every time.</li>
							<li>If the power is good, reflash the firmware or try the current release.</li>
						{:else}
							<li>Restart the node, then update or reflash the firmware if it carries on.</li>
						{/if}
						<li>Once fixed, this note goes away when an admin takes the marker off.</li>
					</ul>
				</div>

				<div class="border-line/60 grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 rounded-[var(--radius)] border px-4 py-3 text-xs tnum">
					<span class="text-fg-faint">First heard</span><span>{when(r.firstSeen)}</span>
					<span class="text-fg-faint">Last heard</span><span>{when(r.lastSeen)}</span>
					<span class="text-fg-faint">Heard by</span>
					<span>{r.observers.map((o) => `${o.name || o.id.slice(0, 8)} (${o.transmissions})`).join(', ')}</span>
					<span class="text-fg-faint">Hops</span><span>{r.hops === 0 ? 'none (heard directly)' : r.hops}</span>
					{#if r.advertAt}<span class="text-fg-faint">Advert's own time</span><span>{new Date(r.advertAt).toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short' })}</span>{/if}
					<span class="text-fg-faint">Packet</span><span class="font-mono">{r.hash}</span>
				</div>
			{:else}
				<p>
					This node was sending the same advert over and over. It hasn't done so in the last 24 hours, so it may be fixed.
					An admin will take this marker off once that's confirmed.
				</p>
			{/if}
			<p class="text-fg-faint text-xs">
				Marker added {ago(n.setAt)} ago by a Ridgeline admin.
				{#if !auth.user}<a href="/login" class="text-signal hover:underline">Sign in</a> to hide it on your maps.{/if}
			</p>
			{#if err}<p class="text-coral text-xs">{err}</p>{/if}
		</div>

		<div class="border-line/70 flex flex-wrap items-center gap-3 border-t px-6 py-3">
			<a
				href="{mobile ? '/m' : ''}/nodes/{n.publicKey}"
				onclick={() => nodeNotices.close()}
				class="bg-signal/15 text-signal border-signal/40 hover:bg-signal/25 rounded-[var(--radius)] border px-4 py-2 text-sm font-600">Open node page</a
			>
			{#if auth.user && !mine}
				<button
					onclick={hide}
					disabled={busy}
					title="Only on your maps, on any device you're signed in on. Show it again from the node's page."
					class="border-line text-fg-dim hover:text-fg rounded-[var(--radius)] border px-3 py-2 text-xs font-600 disabled:opacity-50"
					>Hide on my maps</button
				>
			{/if}
			{#if auth.isAdmin}
				<button
					onclick={takeOff}
					disabled={busy}
					class="border-line text-fg-dim hover:text-fg ml-auto rounded-[var(--radius)] border px-3 py-2 text-xs font-600 disabled:opacity-50"
					>{busy ? 'Taking off…' : 'Take the marker off'}</button
				>
			{/if}
		</div>
	</Modal>
{/if}
