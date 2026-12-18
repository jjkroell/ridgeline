<script lang="ts">
	// Repeating packets: the same bytes transmitted again and again. Repeaters
	// and every hash-based tool drop the copies as duplicates, so a node stuck in
	// a loop (NO Badges, Dec 2026: a boot advert every ~35 s for hours) looks
	// healthy everywhere else. Found in memory on the server from its own receive
	// times — observer clocks play no part. Shared by /admin and /m/admin.
	import { auth } from '$lib/auth.svelte';
	import { repeats, notices as noticesApi, type Repeat } from '$lib/api';
	import { nodeNotices, confirmMarkerChange } from '$lib/node-notices.svelte';
	import { ago } from '$lib/format';

	let { compact = false }: { compact?: boolean } = $props();

	const OPEN_KEY = 'ridgeline-admin-repeats-open';
	let open = $state(false);
	$effect(() => {
		if (typeof localStorage === 'undefined') return;
		try {
			open = localStorage.getItem(OPEN_KEY) === '1';
		} catch {
			/* storage blocked: stay collapsed */
		}
	});
	function toggle() {
		open = !open;
		try {
			localStorage.setItem(OPEN_KEY, open ? '1' : '0');
		} catch {
			/* not remembered, still toggles */
		}
	}

	const shell = $derived(
		compact ? 'border-line/60 bg-panel mb-3 rounded-2xl border overflow-hidden' : 'panel rise mb-6 overflow-hidden'
	);
	const head = $derived(compact ? 'px-4 py-3' : 'px-5 py-3.5');
	const pad = $derived(compact ? 'px-4' : 'px-5');

	let list = $state<Repeat[]>([]);
	let ready = $state(true);
	let loading = $state(false);
	let loaded = $state(false);
	let error = $state('');
	let expanded = $state<Record<string, boolean>>({});

	// Cheap (answered from memory), so load straight away: the header count is
	// the point — an admin should see "2 repeating now" without opening anything.
	async function load() {
		if (!auth.isAdmin) return;
		loading = true;
		error = '';
		try {
			const [r] = await Promise.all([repeats.list(), nodeNotices.load()]);
			list = r.repeats;
			ready = r.ready;
			loaded = true;
		} catch (e) {
			error = String((e as Error).message ?? e);
		} finally {
			loading = false;
		}
	}
	$effect(() => {
		if (auth.isAdmin && !loaded && !loading) load();
	});

	const active = $derived(list.filter((r) => r.active).length);

	// The map marker switch: puts a ring on the node on every map, which opens
	// an explanation (NodeNoticeModal). Stays until switched off here or there.
	let switching = $state('');
	async function setMarker(r: Repeat, on: boolean) {
		if (!r.nodeKey) return;
		if (!(await confirmMarkerChange({ name: what(r), on, claimed: !!r.claimed, active: r.active }))) return;
		switching = r.nodeKey;
		error = '';
		try {
			await noticesApi.set(auth.csrf, { pubkey: r.nodeKey, on, hash: r.hash, name: r.nodeName });
			await nodeNotices.load();
		} catch (e) {
			error = `marker: ${(e as Error).message ?? e}`;
		} finally {
			switching = '';
		}
	}

	// How long the packet has been heard over, in hours (at least a minute).
	function spanH(r: Repeat): number {
		return Math.max(1 / 60, (Date.parse(r.lastSeen) - Date.parse(r.firstSeen)) / 3.6e6);
	}
	function fmtSpan(h: number): string {
		return h < 1 ? `${Math.round(h * 60)} min` : `${h < 10 ? h.toFixed(1) : Math.round(h)} h`;
	}
	// A rapid loop is irregular (19 s gaps, then minutes of quiet), so a typical
	// gap misleads: NO Badges' median gap was 32 s but it averaged ~70/h. Give the
	// average rate and the peak hour. A recurring packet comes back hours apart,
	// where "every ~1.5 h" is what it is.
	function rate(r: Repeat): string {
		const h = spanH(r);
		const n = r.transmissions;
		if (r.kind === 'rapid') {
			const now = r.active ? ` (${r.perHour} in the last hour)` : '';
			return `${n.toLocaleString()} transmissions over ${fmtSpan(h)} · about ${Math.round(n / h)}/h on average, peak ${r.maxPerHour}/h${now}`;
		}
		const gapH = n > 1 ? h / (n - 1) : 0;
		const every = gapH ? ` · comes back about every ${gapH < 1.5 ? `${Math.round(gapH * 60)} min` : `${gapH.toFixed(1)} h`}` : '';
		return `${n.toLocaleString()} transmissions over ${fmtSpan(h)}${every}`;
	}

	function what(r: Repeat): string {
		if (r.nodeKey) return r.nodeName || r.nodeKey.slice(0, 8);
		if (r.sourceHash && r.destHash) return `${r.sourceHash} → ${r.destHash}`;
		return r.hash;
	}

	function diagnosis(r: Repeat): string {
		if (r.payloadType === 'Advert' && r.clockUnset && r.kind === 'rapid')
			return 'Likely a reboot loop: every copy carries the clock a node has at boot, before its time is set. Often a failing battery or brown-out.';
		if (r.payloadType === 'Advert' && r.clockUnset)
			return 'Sent with the clock not set, as at boot: the node has restarted this many times.';
		if (r.payloadType === 'Advert') return 'The node keeps re-sending one advert instead of making a new one.';
		return 'The same encrypted packet keeps being re-sent, so a client or relay is retrying something it should have given up on.';
	}
</script>

<section class={shell}>
	<div class="border-line/70 flex items-center gap-2.5 {open ? 'border-b' : ''} {head}">
		<button onclick={toggle} aria-expanded={open} class="hover:text-signal -m-1 flex min-w-0 flex-1 items-center gap-2.5 p-1 text-left transition-colors">
			<span class="text-fg-faint inline-block shrink-0 text-[0.7rem] transition-transform duration-150" style="transform: rotate({open ? 90 : 0}deg)">▶</span>
			<h2 class="font-display text-fg font-700 tracking-wide {compact ? 'text-xs' : 'text-sm'}">REPEATING PACKETS</h2>
			{#if loaded}
				{#if active > 0}
					<span class="label normal-case text-coral tnum whitespace-nowrap">{active} repeating now</span>
				{/if}
				<span class="label normal-case text-fg-faint tnum whitespace-nowrap">{list.length} in 24h</span>
			{/if}
		</button>
		{#if open}
			<button onclick={() => load()} class="label hover:text-signal shrink-0 transition-colors" disabled={loading}>{loading ? 'Loading…' : 'Refresh'}</button>
		{/if}
	</div>
	{#if open}
		<p class="text-fg-dim border-line/60 border-b py-3 text-xs {pad}">
			Packets transmitted again and again with identical bytes. Repeaters drop the copies as duplicates, so nothing else notices.
			Timed by this server's clock, so observer clocks don't matter. Listed for 24 h after they were last heard.
		</p>
		{#if error}
			<div class="text-coral py-3 text-xs {pad}">{error}</div>
		{/if}
		{#if !ready}
			<div class="text-fg-faint py-3 text-xs {pad}">Still loading the last 24 h after a restart. Check again in a minute.</div>
		{/if}
		<div class="divide-line/60 divide-y">
			{#each list as r (r.hash)}
				<div class="py-3 {pad}">
					<div class="flex flex-wrap items-center gap-x-3 gap-y-1">
						<span class="h-2 w-2 shrink-0 rounded-full" style="background:var(--color-{r.active ? 'coral' : 'line'})"></span>
						{#if r.nodeKey}
							<a href="/nodes/{r.nodeKey}" class="text-fg hover:text-signal font-600">{what(r)}</a>
						{:else}
							<span class="text-fg font-600 font-mono text-sm">{what(r)}</span>
						{/if}
						<span class="bg-line/60 text-fg-dim rounded-full px-2 py-0.5 text-[0.62rem] font-600">{r.payloadType}</span>
						<span class="label normal-case {r.kind === 'rapid' ? 'text-coral' : 'text-amber'}">{r.kind}</span>
						{#if r.clockUnset}<span class="label normal-case text-amber">clock not set</span>{/if}
						<span class="label normal-case text-fg-faint tnum ml-auto"
							>{r.active ? 'heard' : 'last heard'} {ago(r.lastSeen)}</span
						>
					</div>
					<div class="text-fg-dim mt-1 pl-5 text-xs tnum">
						{rate(r)} · {r.hops === 0 ? 'zero-hop' : `${r.hops} hops`} · hash <span class="font-mono">{r.hash}</span>
					</div>
					<div class="text-fg-faint mt-1 pl-5 text-xs">{diagnosis(r)}</div>
					<div class="mt-1.5 flex flex-wrap items-center gap-x-4 gap-y-2 pl-5">
						<button onclick={() => (expanded[r.hash] = !expanded[r.hash])} class="label hover:text-signal"
							>{expanded[r.hash] ? 'hide' : 'show'} {r.observers.length} observer{r.observers.length === 1 ? '' : 's'}</button
						>
						{#if r.nodeKey}
							{@const on = nodeNotices.has(r.nodeKey)}
							<!-- Switch last, at the right edge, so the text changing length
							     grows leftward and the switch itself never moves. -->
							<label class="ml-auto flex basis-full cursor-pointer items-center justify-end gap-2 text-xs sm:basis-auto {on ? 'text-fg' : 'text-fg-dim'}">
								<span class="text-right">Marker on the maps{on ? ' (everyone sees it)' : ''}</span>
								<button
									type="button"
									role="switch"
									aria-checked={on}
									aria-label="Show a marker on {what(r)} on every map"
									disabled={switching === r.nodeKey}
									onclick={() => setMarker(r, !on)}
									class="relative h-5 w-9 shrink-0 rounded-full transition-colors disabled:opacity-50 {on ? '' : 'bg-line'}"
									style={on ? 'background:#ff9f0a' : ''}
								>
									<span class="absolute top-0.5 left-0.5 h-4 w-4 rounded-full bg-white shadow transition-transform {on ? 'translate-x-4' : ''}"></span>
								</button>
							</label>
						{/if}
					</div>
					{#if expanded[r.hash]}
						<div class="mt-1.5 flex flex-wrap gap-1.5 pl-5">
							{#each r.observers as o (o.id)}
								<span class="border-line/60 text-fg-dim rounded-[var(--radius)] border px-2 py-0.5 text-[0.68rem] tnum"
									>{o.name || o.id.slice(0, 8)} · {o.transmissions}</span
								>
							{/each}
						</div>
					{/if}
				</div>
			{/each}
			{#if loaded && ready && list.length === 0}
				<div class="text-fg-faint py-6 text-center text-sm {pad}">Nothing repeating in the last 24 h.</div>
			{/if}
		</div>
	{/if}
</section>
