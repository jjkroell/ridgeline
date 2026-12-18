<!--
  The devices behind the mesh health meter, opened from its red or amber band.
  Devices are named only once an admin has confirmed it; the rest are listed by
  role and cause. Shared by the desktop and mobile Overview.
-->
<script lang="ts">
	import Modal from './Modal.svelte';
	import type { MeshHealth, HealthDevice } from '$lib/api';
	import { ago } from '$lib/format';
	import { bandColor, deviceLabel } from '$lib/mesh-health';

	let {
		health,
		band,
		base = '',
		onclose
	}: { health: MeshHealth; band: 'red' | 'amber'; base?: string; onclose: () => void } = $props();

	const red = $derived(health.devices.filter((d) => d.band === 'red'));
	const amber = $derived(health.devices.filter((d) => d.band === 'amber'));
	const first = $derived(band === 'red' ? red : amber);
	const second = $derived(band === 'red' ? amber : red);
	const heading = (b: 'red' | 'amber') => (b === 'red' ? 'Hurting the mesh now' : 'Worth a look');
	const other = $derived(band === 'red' ? 'amber' : 'red');
	const unnamed = $derived(health.devices.some((d) => !d.named));
	let why = $state(false);
</script>

{#snippet row(d: HealthDevice)}
	<li class="py-3">
		<div class="flex items-center gap-2.5">
			<span class="h-2.5 w-2.5 shrink-0 rounded-full" style="background:{bandColor(d.band)}"></span>
			{#if d.named && d.publicKey}
				<a href="{base}/nodes/{d.publicKey}" class="text-fg hover:text-signal min-w-0 truncate font-600">{deviceLabel(d)}</a>
			{:else}
				<span class="text-fg min-w-0 truncate font-600">{deviceLabel(d)}<span class="text-fg-faint font-400">{' · not named'}</span></span>
			{/if}
			<span class="text-fg-faint tnum ml-auto shrink-0 text-xs">{d.band === 'red' ? 'heard' : 'last'} {ago(d.lastSeen)} ago</span>
		</div>
		{#each d.causes as c (c.code)}
			<p class="text-fg-dim mt-1 pl-5 text-sm leading-snug">{c.text}</p>
		{/each}
	</li>
{/snippet}

{#snippet section(b: 'red' | 'amber', list: HealthDevice[])}
	<h3 class="label mt-1 flex items-center gap-2" style="color:{bandColor(b)}">{heading(b)} · {list.length}</h3>
	{#if list.length}
		<ul class="divide-line/60 divide-y">
			{#each list as d, i (d.publicKey ?? `${b}-${i}`)}{@render row(d)}{/each}
		</ul>
	{:else}
		<p class="text-fg-faint py-3 text-sm">
			{b === 'red' ? 'No device is hurting the mesh right now.' : 'Nothing to keep an eye on.'}
		</p>
	{/if}
{/snippet}

<Modal {onclose}>
	<div class="border-line/70 flex items-center gap-3 border-b px-5 py-4">
		<div class="min-w-0">
			<div class="label">Mesh health</div>
			<h2 class="font-display text-fg text-lg font-700">
				{health.label} · <span class="tnum">{health.score}</span><span class="text-fg-faint text-sm">/100</span>
			</h2>
		</div>
		<button onclick={onclose} class="text-fg-faint hover:text-fg ml-auto p-1 text-xl leading-none" aria-label="Close">×</button>
	</div>
	<div class="min-h-0 flex-1 overflow-y-auto px-5 py-4">
		{@render section(band, first)}
		{#if second.length}
			<div class="mt-4">{@render section(other, second)}</div>
		{/if}
		{#if unnamed}
			<p class="text-fg-faint mt-4 text-xs leading-relaxed">
				Devices are named here once an admin has checked them. Until then they are listed by type only.
			</p>
		{/if}
		<p class="text-fg-faint mt-3 text-xs leading-relaxed">
			Only what Ridgeline's observers hear is measured: re-sending the same packet over and over, and advertising far more
			often than normal. It can't see collisions or lost packets directly.
		</p>
		<button onclick={() => (why = !why)} class="label hover:text-signal mt-4" aria-expanded={why}>{why ? '▾' : '▸'} Why this score</button>
		{#if why}
			<ul class="mt-2 space-y-1.5 text-xs">
				{#each health.factors as f (f.label)}
					<li class="flex gap-2">
						<span class="text-fg w-28 shrink-0 font-600">{f.label}</span>
						<span class="text-fg-dim flex-1">{f.detail}</span>
						<span class="tnum shrink-0 {f.points ? 'text-coral' : 'text-fg-faint'}">−{f.points}</span>
					</li>
				{/each}
			</ul>
		{/if}
	</div>
</Modal>
