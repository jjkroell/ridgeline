<script lang="ts">
	// Problem traffic (was "Repeating packets"). Two checks:
	// 1. Flood requests: one sender (known by a key byte) asking nodes for
	//    status/telemetry/logins by flood, far too often — each request is new,
	//    so check 2 never sees it, but every repeater relays it (EE, Dec 2026:
	//    ~40 an hour for weeks, ~95,000 receptions a day).
	// 2. The same bytes transmitted again and again. Repeaters
	// and every hash-based tool drop the copies as duplicates, so a node stuck in
	// a loop (NO Badges, Dec 2026: a boot advert every ~35 s for hours) looks
	// healthy everywhere else. Found in memory on the server from its own receive
	// times — observer clocks play no part. Shared by /admin and /m/admin.
	import { auth } from '$lib/auth.svelte';
	import { repeats, notices as noticesApi, type Repeat, type KeyMatch, type FloodRequester } from '$lib/api';
	import KeyMatchList from './KeyMatchList.svelte';
	import { nodeNotices, confirmMarkerChange } from '$lib/node-notices.svelte';
	import { ago, roleLabel, roleColor } from '$lib/format';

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
	let flood = $state<FloodRequester[]>([]);
	const floodShown = $derived(flood.filter((f) => !f.fixedAt));
	const floodFixed = $derived(flood.length - floodShown.length);
	const floodNow = $derived(floodShown.filter((f) => f.band === 'red').length);
	let ready = $state(true);
	let loading = $state(false);
	let loaded = $state(false);
	let tried = $state(false); // auto-load once; after a failure, Refresh retries
	let error = $state('');
	let expanded = $state<Record<string, boolean>>({});

	// Cheap (answered from memory), so load straight away: the header count is
	// the point — an admin should see "2 repeating now" without opening anything.
	async function load() {
		if (!auth.isAdmin) return;
		tried = true;
		loading = true;
		error = '';
		try {
			const [r] = await Promise.all([repeats.list(), nodeNotices.load()]);
			list = r.repeats;
			flood = r.floodRequests ?? [];
			ready = r.ready;
			loaded = true;
		} catch (e) {
			error = String((e as Error).message ?? e);
		} finally {
			loading = false;
		}
	}
	$effect(() => {
		if (auth.isAdmin && !tried) load();
	});

	// An ack paired with the message it answers is shown inside that message's
	// row: one case, not two.
	const byHash = $derived(new Map(list.map((r) => [r.hash, r])));
	const ackOf = (r: Repeat) => (r.ackHash ? byHash.get(r.ackHash) : undefined);
	// Nodes an admin marked fixed on Mesh Health, quiet since: kept out of the list.
	const fixedCount = $derived(list.filter((r) => r.fixedAt && !(r.answersHash && byHash.has(r.answersHash))).length);
	const cases = $derived(list.filter((r) => !r.fixedAt && !(r.answersHash && byHash.has(r.answersHash))));
	const active = $derived(cases.filter((r) => r.active || ackOf(r)?.active).length);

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
		if (r.periodSec) {
			const unheard = r.missedSlots ? ` · ${r.missedSlots} more on that timer went unheard` : '';
			return `${timer(r)} · heard ${n.toLocaleString()} times over ${fmtSpan(h)}${unheard}`;
		}
		const gapH = n > 1 ? h / (n - 1) : 0;
		const every = gapH ? ` · comes back about every ${gapH < 1.5 ? `${Math.round(gapH * 60)} min` : `${gapH.toFixed(1)} h`}` : '';
		return `${n.toLocaleString()} transmissions over ${fmtSpan(h)}${every}`;
	}

	// "Hourly, around :52 past the hour". A schedule whose slots observers miss
	// would otherwise read as a misleading average ("every 2.6 h").
	function timer(r: Repeat): string {
		const p = r.periodSec ?? 0;
		const hours = p / 3600;
		const whole = Math.round(hours);
		const onHours = whole >= 1 && Math.abs(hours - whole) <= 0.02 * whole;
		let every: string;
		if (onHours) every = whole === 1 ? 'Hourly' : `Every ${whole} h`;
		else if (p < 5400) every = `Every ${Math.round(p / 60)} min`;
		else every = `Every ${hours.toFixed(1)} h`;
		if (!onHours) return `${every} on a timer`;
		const mm = String(new Date(r.lastSeen).getMinutes()).padStart(2, '0');
		return `${every}, around :${mm} past the hour`;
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
		if (r.payloadType === 'Ack')
			return 'An acknowledgement re-sent with identical bytes. The message it answers isn\'t being heard by observers, so look for its sender out of their range.';
		const ack = ackOf(r);
		const room = r.sourceNodes?.some((n) => n.role === 'RoomServer');
		const to = r.destHash ?? 'the recipient';
		const from = r.sourceHash ?? 'the sender';
		let t = ack
			? `${to} acknowledges it about a second later every time, so it is getting through. The ack is only a side effect: ${to} has forgotten the message, takes each copy as new and acknowledges it again. Whatever sends the message never gets that acknowledgement back, so it keeps retrying${r.periodSec ? ' on a timer' : ''}.`
			: 'The same encrypted packet keeps being re-sent with identical bytes: something is retrying or replaying a message it should have given up on.';
		if (room)
			t += ` ${from} matches a room server, and room servers re-push a post to a member until it's acknowledged. Ask its operator what it's still trying to deliver to ${to}.`;
		return t;
	}

	function age(n: KeyMatch): string {
		return n.lastSeen ? ago(n.lastSeen) : '';
	}
</script>

<section class={shell}>
	<div class="border-line/70 flex items-center gap-2.5 {open ? 'border-b' : ''} {head}">
		<button onclick={toggle} aria-expanded={open} class="hover:text-signal -m-1 flex min-w-0 flex-1 flex-wrap items-center gap-x-2.5 gap-y-0.5 p-1 text-left transition-colors">
			<span class="text-fg-faint inline-block shrink-0 text-[0.7rem] transition-transform duration-150" style="transform: rotate({open ? 90 : 0}deg)">▶</span>
			<h2 class="font-display text-fg font-700 tracking-wide whitespace-nowrap {compact ? 'text-xs' : 'text-sm'}">PROBLEM TRAFFIC</h2>
			{#if loaded}
				{#if floodNow > 0}
					<span class="label normal-case text-coral tnum whitespace-nowrap">{floodNow} flooding now</span>
				{/if}
				{#if active > 0}
					<span class="label normal-case text-coral tnum whitespace-nowrap">{active} repeating now</span>
				{/if}
				<span class="label normal-case text-fg-faint tnum whitespace-nowrap">{cases.length + floodShown.length} in 24h</span>
			{/if}
		</button>
		{#if open}
			<button onclick={() => load()} class="label hover:text-signal shrink-0 transition-colors" disabled={loading}>{loading ? 'Loading…' : 'Refresh'}</button>
		{/if}
	</div>
	{#if open}
		<p class="text-fg-dim border-line/60 border-b py-3 text-xs {pad}">
			Traffic that costs the mesh airtime it shouldn't, and that other tools miss. Each case stays listed for 24 h after it was last
			heard. Both checks count on this server's own clock, so wrong observer clocks don't matter.
		</p>
		{#if error}
			<div class="text-coral py-3 text-xs {pad}">{error}</div>
		{/if}
		{#if !ready}
			<div class="text-fg-faint py-3 text-xs {pad}">Still loading the last 24 h after a restart. Check again in a minute.</div>
		{/if}
		<div class="border-line/60 bg-line/15 border-b py-2 {pad}">
			<h3 class="label">Too many flood requests</h3>
			<p class="text-fg-faint mt-0.5 text-[0.68rem]">
				One sender asking nodes for status, telemetry or a login by flood, many times an hour. Each request is new, so it isn't a
				repeat, but every repeater relays it across the mesh. Listed at 48+ in a day with 12+ in one hour; red at 24+ in the last hour.
			</p>
		</div>
		<div class="divide-line/60 border-line/60 divide-y border-b">
			{#each floodShown as f (f.sourceHash)}
				{@const peak = Math.max(1, ...f.hourly)}
				<div class="py-3 {pad}">
					<div class="flex flex-wrap items-center gap-x-3 gap-y-1">
						<span class="h-2 w-2 shrink-0 rounded-full" style="background:var(--color-{f.band === 'red' ? 'coral' : 'amber'})"></span>
						<span class="text-fg font-600">Sender <span class="font-mono">{f.sourceHash}</span></span>
						<span class="bg-line/60 text-fg-dim rounded-full px-2 py-0.5 text-[0.62rem] font-600">Request</span>
						<span class="label normal-case {f.band === 'red' ? 'text-coral' : 'text-amber'}">{f.band === 'red' ? 'now' : 'earlier today'}</span>
						<span class="label normal-case text-fg-faint tnum ml-auto">{f.active ? 'heard' : 'last heard'} {ago(f.lastSeen)}</span>
					</div>
					<div class="text-fg-dim mt-1 pl-5 text-xs tnum">
						{f.requests.toLocaleString()} flood requests in 24 h · {f.perHour} in the last hour, peak {f.maxPerHour}/h · heard
						{f.heard.toLocaleString()} times by {f.observers} observer{f.observers === 1 ? '' : 's'} · up to {f.maxHops} hops
					</div>
					<!-- Requests per hour over the day, oldest left. -->
					<div class="mt-1.5 flex h-6 items-end gap-px pl-5" title="Flood requests each hour, last 24 h (oldest left)">
						{#each f.hourly as n, i (i)}
							<div
								class="w-1.5 rounded-t-[1px] sm:w-2"
								style="height:{Math.max(n ? 8 : 2, (n / peak) * 100)}%;background:{n >= 24 ? 'var(--color-coral)' : n >= 12 ? 'var(--color-amber)' : 'var(--color-line)'}"
							></div>
						{/each}
					</div>
					<div class="mt-1.5 grid gap-1 pl-5 text-xs" style="grid-template-columns: auto 1fr">
						<span class="text-fg-faint whitespace-nowrap">From <span class="font-mono">{f.sourceHash}</span></span>
						<span class="text-fg-dim min-w-0"><span class="text-fg-faint">Possible senders:</span> <KeyMatchList nodes={f.sourceNodes} /></span>
						{#each f.dests.slice(0, 6) as d (d.hash)}
							<span class="text-fg-faint whitespace-nowrap tnum">To <span class="font-mono">{d.hash}</span></span>
							<span class="text-fg-dim min-w-0"
								><span class="text-fg-faint tnum">{d.requests.toLocaleString()} request{d.requests === 1 ? '' : 's'} · possible nodes:</span>
								<KeyMatchList nodes={d.destNodes} /></span
							>
						{/each}
						{#if f.dests.length > 6}
							<span></span><span class="text-fg-faint">and {f.dests.length - 6} more targets</span>
						{/if}
					</div>
					<div class="text-fg-faint mt-0.5 pl-5 text-[0.68rem]">
						A request only carries the first two characters of each node's ID, so each list is every known node that could be the one,
						and only one of them is. Usually an app or script polling
						repeaters on a timer; sending to a known path instead of by flood, or polling less often, fixes it.
					</div>
				</div>
			{/each}
			{#if loaded && ready && floodShown.length === 0}
				<div class="text-fg-faint py-4 text-center text-sm {pad}">No sender over the limit in the last 24 h.</div>
			{/if}
			{#if floodFixed}
				<div class="text-fg-faint py-2.5 text-xs {pad}">
					{floodFixed} more marked fixed on Mesh Health and back to normal since. Listed again if it gets busy again.
				</div>
			{/if}
		</div>
		<div class="border-line/60 bg-line/15 border-b py-2 {pad}">
			<h3 class="label">Same packet over and over</h3>
			<p class="text-fg-faint mt-0.5 text-[0.68rem]">
				Packets transmitted again and again with identical bytes. Repeaters drop the copies as duplicates, so nothing else notices.
			</p>
		</div>
		<div class="divide-line/60 divide-y">
			{#each cases as r (r.hash)}
				{@const ack = ackOf(r)}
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
					{#if ack}
						<div class="text-fg-dim mt-1 pl-5 text-xs tnum">
							Answered by an acknowledgement each time · {ack.transmissions.toLocaleString()} heard · hash <span class="font-mono">{ack.hash}</span>
						</div>
					{/if}
					{#if r.sourceHash || r.destHash}
						<!-- One byte of each key: a shortlist, not an identification. -->
						<div class="mt-1.5 grid gap-1 pl-5 text-xs" style="grid-template-columns: auto 1fr">
							{#each [{ label: 'From', h: r.sourceHash, nodes: r.sourceNodes }, { label: 'To', h: r.destHash, nodes: r.destNodes }] as side (side.label)}
								{#if side.h}
									<span class="text-fg-faint whitespace-nowrap">{side.label} <span class="font-mono">{side.h}</span></span>
									<span class="text-fg-dim"><span class="text-fg-faint">Possible nodes:</span> 
										{#each side.nodes ?? [] as n, i (n.pubkey)}{i > 0 ? ', ' : ''}<span class="whitespace-nowrap"
											><a href="/nodes/{n.pubkey}" class="hover:text-signal text-fg">{n.name || n.pubkey.slice(0, 8)}</a
											>{#if n.role}{' '}<span class="text-[0.62rem]" style="color:{roleColor(n.role)}">{roleLabel(n.role)}</span>{/if}{#if age(n)}<span
													class="text-fg-faint">{` · heard ${age(n)} ago`}</span
												>{/if}</span
										>{:else}<span class="text-fg-faint">no known node</span>{/each}
									</span>
								{/if}
							{/each}
						</div>
						<div class="text-fg-faint mt-0.5 pl-5 text-[0.68rem]">
							A message carries one byte of each key, so these are the known nodes it could be.
						</div>
					{/if}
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
			{#if loaded && ready && cases.length === 0}
				<div class="text-fg-faint py-6 text-center text-sm {pad}">Nothing repeating in the last 24 h.</div>
			{/if}
			{#if fixedCount}
				<div class="text-fg-faint py-2.5 text-xs {pad}">
					{fixedCount} more from {fixedCount === 1 ? 'a device' : 'devices'} marked fixed on Mesh Health, quiet since. They come back here if they repeat again.
				</div>
			{/if}
		</div>
	{/if}
</section>
