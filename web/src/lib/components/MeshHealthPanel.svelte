<script lang="ts">
	// Mesh health meter, admin side: every device on it, named, and a switch to
	// let each be named on the public meter. Until switched on, the public sees
	// only "A repeater" and the cause. Shared by /admin and /m/admin.
	import { auth } from '$lib/auth.svelte';
	import { meshHealth, type MeshHealth, type HealthDevice } from '$lib/api';
	import { confirmer } from '$lib/confirm.svelte';
	import { ago, roleLabel, roleColor } from '$lib/format';
	import { bandColor } from '$lib/mesh-health';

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

	let data = $state<MeshHealth | null>(null);
	let loading = $state(false);
	let error = $state('');

	// From memory on the server: cheap, so load at once for the header count.
	async function load() {
		if (!auth.isAdmin) return;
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
		if (auth.isAdmin && !data && !loading) load();
	});

	const unnamed = $derived(data?.devices.filter((d) => !d.named).length ?? 0);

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
				<span class="label normal-case tnum whitespace-nowrap" style="color:{bandColor(data.band)}">{data.score} · {data.label}</span>
				{#if data.red}<span class="label normal-case text-coral tnum whitespace-nowrap">{data.red} red</span>{/if}
				{#if data.amber}<span class="label normal-case text-amber tnum whitespace-nowrap">{data.amber} amber</span>{/if}
				{#if unnamed}<span class="label normal-case text-fg-faint tnum whitespace-nowrap">{unnamed} not named</span>{/if}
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
			{#each data?.devices ?? [] as d (d.publicKey)}
				<div class="py-3 {pad}">
					<div class="flex flex-wrap items-center gap-x-3 gap-y-1">
						<span class="h-2 w-2 shrink-0 rounded-full" style="background:{bandColor(d.band)}"></span>
						<a href="/nodes/{d.publicKey}" class="text-fg hover:text-signal font-600">{d.name || d.publicKey?.slice(0, 8)}</a>
						{#if d.role}<span class="text-[0.62rem]" style="color:{roleColor(d.role)}">{roleLabel(d.role)}</span>{/if}
						{#if d.claimed}<span class="label normal-case text-fg-faint">claimed</span>{/if}
						<span class="label normal-case text-fg-faint tnum ml-auto">last {ago(d.lastSeen)} ago</span>
					</div>
					{#each d.causes as c (c.code)}
						<div class="text-fg-dim mt-1 pl-5 text-xs">{c.text}</div>
					{/each}
					{#if d.perHour}
						<div class="text-fg-faint mt-1 pl-5 text-xs tnum">
							{d.perHour} extra transmissions in the last hour · {d.channelPct.toFixed(2)}% of the airtime where it was heard
						</div>
					{/if}
					<div class="mt-1.5 flex justify-end pl-5">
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
					</div>
				</div>
			{/each}
			{#if data?.ready && data.devices.length === 0}
				<div class="text-fg-faint py-6 text-center text-sm {pad}">No devices are causing problems right now.</div>
			{/if}
		</div>
		{#if data?.ready}
			<div class="border-line/60 text-fg-faint border-t py-2.5 text-[0.68rem] {pad}">
				{#each data.factors as f, i (f.label)}{i ? ' · ' : ''}{f.label} −{f.points}{/each}
			</div>
		{/if}
	{/if}
</section>
