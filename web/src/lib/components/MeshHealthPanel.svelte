<script lang="ts">
	import { EX } from '$lib/expert-tips';
	// Mesh health meter, admin side: every device on it, named, and a switch to
	// let each be named on the public meter. Until switched on, the public sees
	// only "A repeater" and the cause. Shared by /admin and /m/admin.
	import { auth } from '$lib/auth.svelte';
	import { meshHealth, type MeshHealth, type HealthDevice, type HealthFixed } from '$lib/api';
	import { confirmer } from '$lib/confirm.svelte';
	import { ago, roleLabel, roleColor } from '$lib/format';
	import { bandColor } from '$lib/mesh-health';
	import { healthTips } from '$lib/mesh-health-tips';
	import Tooltip from './Tooltip.svelte';
	import KeyMatchList from './KeyMatchList.svelte';

	let { compact = false }: { compact?: boolean } = $props();

	const OPEN_KEY = 'ridgeline-admin-meshhealth-open';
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

	let data = $state<(MeshHealth & { fixed?: HealthFixed[] }) | null>(null);
	let loading = $state(false);
	let error = $state('');

	// From memory on the server: cheap, so load at once for the header count.
	let tried = false; // auto-load once; after a failure, Refresh retries
	async function load() {
		if (!auth.isAdmin) return;
		tried = true;
		loading = true;
		error = '';
		try {
			data = await meshHealth.admin();
		} catch (e) {
			error = String((e as Error).message ?? e);
		} finally {
			loading = false;
		}
	}
	$effect(() => {
		if (auth.isAdmin && !tried) load();
	});

	// A flood-request sender is only a key byte: it can't be named, so it isn't counted.
	const unnamed = $derived((data?.devices ?? []).filter((d) => d.publicKey && !d.named).length);
	const devKey = (d: HealthDevice) => d.publicKey || `req:${d.sourceHash}`;
	const fixedLabel = (f: HealthFixed) => (f.publicKey.length === 2 ? `Flood requests from ${f.publicKey}` : f.name || f.publicKey.slice(0, 8));

	let fixing = $state('');
	// The owner fixed it: what it did so far stops counting against the mesh.
	async function setFixed(pubkey: string, name: string, on: boolean) {
		if (on) {
			const ok = await confirmer.ask({
				title: `Mark ${name} fixed?`,
				message: `It comes off the meter now and the score is worked out again without it. If it starts causing trouble again, it is listed again.`,
				confirmLabel: 'Mark fixed',
				cancelLabel: 'Cancel'
			});
			if (!ok) return;
		}
		fixing = pubkey;
		error = '';
		try {
			await meshHealth.setFixed(auth.csrf, { pubkey, on, name });
			// The server has already re-scored (it waits for that), so this is fresh.
			await load();
		} catch (e) {
			error = `fixed: ${(e as Error).message ?? e}`;
		} finally {
			fixing = '';
		}
	}

	let switching = $state('');
	async function setNamed(d: HealthDevice, on: boolean) {
		if (!d.publicKey) return;
		const name = d.name || d.publicKey.slice(0, 8);
		const ok = await confirmer.ask({
			title: on ? `Name ${name} on the mesh health meter?` : `Stop naming ${name}?`,
			message: on
				? `Everyone who opens the meter will see ${name} listed by name, with the cause shown here. It stays named if it comes back later, until you switch this off.`
				: `The public meter goes back to listing it as "A ${roleLabel(d.role ?? '').toLowerCase() || 'device'}" with its cause.`,
			confirmLabel: on ? 'Name it' : 'Stop naming it',
			cancelLabel: 'Cancel'
		});
		if (!ok) return;
		switching = d.publicKey;
		error = '';
		try {
			await meshHealth.setNamed(auth.csrf, { pubkey: d.publicKey, on, name });
			await load();
		} catch (e) {
			error = `naming: ${(e as Error).message ?? e}`;
		} finally {
			switching = '';
		}
	}
</script>

<section class={shell}>
	<div class="border-line/70 flex items-center gap-2.5 {open ? 'border-b' : ''} {head}">
		<button onclick={toggle} aria-expanded={open} class="hover:text-signal -m-1 flex min-w-0 flex-1 items-center gap-2.5 p-1 text-left transition-colors">
			<span class="text-fg-faint inline-block shrink-0 text-[0.7rem] transition-transform duration-150" style="transform: rotate({open ? 90 : 0}deg)">▶</span>
			<h2 class="font-display text-fg font-700 tracking-wide {compact ? 'text-xs' : 'text-sm'}">MESH HEALTH</h2>
			{#if data?.ready}
				<Tooltip text="{healthTips.score} {healthTips.band}" expert={EX.healthScore}><span class="label normal-case tnum whitespace-nowrap" style="color:{bandColor(data.band)}">{data.score} · {data.label}</span></Tooltip>
				{#if data.red}<Tooltip text={healthTips.red} expert={EX.healthRed}><span class="label normal-case text-coral tnum whitespace-nowrap">{data.red} red</span></Tooltip>{/if}
				{#if data.amber}<Tooltip text={healthTips.amber} expert={EX.healthAmber}><span class="label normal-case text-amber tnum whitespace-nowrap">{data.amber} amber</span></Tooltip>{/if}
				{#if unnamed}<Tooltip text={healthTips.unnamed} expert={EX.healthUnnamed}><span class="label normal-case text-fg-faint tnum whitespace-nowrap">{unnamed} not named</span></Tooltip>{/if}
			{/if}
		</button>
		{#if open}
			<button onclick={() => load()} class="label hover:text-signal shrink-0 transition-colors" disabled={loading}>{loading ? 'Loading…' : 'Refresh'}</button>
		{/if}
	</div>
	{#if open}
		<p class="text-fg-dim border-line/60 border-b py-3 text-xs {pad}">
			The devices on the public meter on the Overview. The public sees each one as "A repeater" and its cause until you name
			it here. Naming stays on if the device comes back later, until you switch it off.
		</p>
		{#if error}
			<div class="text-coral py-3 text-xs {pad}">{error}</div>
		{/if}
		{#if data && !data.ready}
			<div class="text-fg-faint py-3 text-xs {pad}">Still measuring after a restart. Check again in a minute.</div>
		{/if}
		<div class="divide-line/60 divide-y">
			{#each data?.devices ?? [] as d (devKey(d))}
				{@const key = d.publicKey || d.sourceHash || ''}
				{@const label = d.publicKey ? d.name || d.publicKey.slice(0, 8) : `Sender ${d.sourceHash}`}
				<div class="py-3 {pad}">
					<div class="flex flex-wrap items-center gap-x-3 gap-y-1">
						<span class="h-2 w-2 shrink-0 rounded-full" style="background:{bandColor(d.band)}"></span>
						{#if d.publicKey}
							<a href="/nodes/{d.publicKey}" class="text-fg hover:text-signal font-600">{label}</a>
						{:else}
							<span class="text-fg font-600">Sender <span class="font-mono">{d.sourceHash}</span></span>
						{/if}
						{#if d.role}<span class="text-[0.62rem]" style="color:{roleColor(d.role)}">{roleLabel(d.role)}</span>{/if}
						{#if d.claimed}<span class="label normal-case text-fg-faint">claimed</span>{/if}
						<Tooltip text={healthTips.lastHeard} expert={EX.healthLastHeard} class="ml-auto"><span class="label normal-case text-fg-faint tnum">last {ago(d.lastSeen)} ago</span></Tooltip>
					</div>
					{#each d.causes as c (c.code)}
						<div class="text-fg-dim mt-1 pl-5 text-xs">{c.text}</div>
					{/each}
					{#if d.sourceHash}
						<div class="text-fg-dim mt-1 pl-5 text-xs">
							<span class="text-fg-faint">Possible senders:</span> <KeyMatchList nodes={d.candidates} />
						</div>
						<div class="text-fg-faint mt-0.5 pl-5 text-[0.68rem]">
							A request only carries the first two characters of its sender's ID, so this is every known node that could be the one. The public meter shows it as "A device".
						</div>
					{/if}
					{#if d.perHour}
						<div class="text-fg-faint mt-1 pl-5 text-xs tnum">
							<Tooltip text={healthTips.perHour} expert={EX.healthPerHour}><span>{d.sourceHash ? `${d.perHour} flood requests` : `${d.perHour} extra transmissions`} in the last hour</span></Tooltip> · <Tooltip text={healthTips.channelPct} expert={EX.healthChannelPct}><span>{d.channelPct.toFixed(2)}% of the airtime where it was heard</span></Tooltip>
						</div>
					{/if}
					<div class="mt-1.5 flex flex-wrap items-center justify-end gap-x-4 gap-y-2 pl-5">
						<button
							type="button"
							disabled={fixing === key}
							onclick={() => setFixed(key, d.publicKey ? label : `flood requests from ${d.sourceHash}`, true)}
							title="The owner fixed it: take it off the meter now"
							class="border-line text-fg-dim hover:border-signal hover:text-signal rounded-[var(--radius)] border px-2.5 py-1 text-xs transition-colors disabled:opacity-50"
							>{fixing === key ? 'Marking…' : 'Fixed'}</button
						>
						{#if d.publicKey}
						<label class="flex cursor-pointer items-center justify-end gap-2 text-xs {d.named ? 'text-fg' : 'text-fg-dim'}">
							<span class="text-right">Named on the public meter</span>
							<button
								type="button"
								role="switch"
								aria-checked={d.named}
								aria-label="Name {d.name} on the public mesh health meter"
								disabled={switching === d.publicKey}
								onclick={() => setNamed(d, !d.named)}
								class="relative h-5 w-9 shrink-0 rounded-full transition-colors disabled:opacity-50 {d.named ? 'bg-signal' : 'bg-line'}"
							>
								<span class="absolute top-0.5 left-0.5 h-4 w-4 rounded-full bg-white shadow transition-transform {d.named ? 'translate-x-4' : ''}"></span>
							</button>
						</label>
						{/if}
					</div>
				</div>
			{/each}
			{#if data?.ready && !data.devices?.length}
				<div class="text-fg-faint py-6 text-center text-sm {pad}">No devices are causing problems right now.</div>
			{/if}
		</div>
		{#if data?.fixed?.length}
			<div class="border-line/60 border-t py-3 {pad}">
				<div class="label mb-1.5">Marked fixed</div>
				{#each data.fixed as f (f.publicKey)}
					<div class="flex items-center gap-3 py-1 text-xs">
						{#if f.publicKey.length === 2}
							<span class="text-fg-dim truncate">{fixedLabel(f)}</span>
						{:else}
							<a href="/nodes/{f.publicKey}" class="text-fg-dim hover:text-signal truncate">{fixedLabel(f)}</a>
						{/if}
						<span class="text-fg-faint tnum">{ago(f.fixedAt)} ago</span>
						<button
							type="button"
							disabled={fixing === f.publicKey}
							onclick={() => setFixed(f.publicKey, fixedLabel(f), false)}
							class="text-signal ml-auto hover:underline disabled:opacity-50">Undo</button
						>
					</div>
				{/each}
				<p class="text-fg-faint mt-1 text-[0.68rem]">Trouble heard before the mark no longer counts. A mark lapses after a day, when nothing from before it is left.</p>
			</div>
		{/if}
		{#if data?.ready}
			<div class="border-line/60 text-fg-faint border-t py-2.5 text-[0.68rem] {pad}">
				{#each data.factors as f, i (f.label)}{i ? ' · ' : ''}<Tooltip text="{f.detail} {healthTips.factor[f.label] ?? ''}" expert={f.label === 'Airtime' ? EX.healthAirtimePenalty : f.label === 'Devices' ? EX.healthDevices : EX.healthWasted}><span>{f.label} −{f.points}</span></Tooltip>{/each}
			</div>
		{/if}
	{/if}
</section>
