<!--
  The devices behind the mesh health meter and why the score is what it is.
  Devices are named only once an admin has confirmed it; the rest are listed by
  role and cause. Shared by the desktop and mobile Overview.
-->
<script lang="ts">
	import { EX } from '$lib/expert-tips';
	import { untrack } from 'svelte';
	import Modal from './Modal.svelte';
	import type { MeshHealth, HealthDevice } from '$lib/api';
	import { ago } from '$lib/format';
	import { bandColor, deviceLabel } from '$lib/mesh-health';
	import { healthTips } from '$lib/mesh-health-tips';
	import Tooltip from './Tooltip.svelte';

	let {
		health,
		base = '',
		onclose
	}: { health: MeshHealth; base?: string; onclose: () => void } = $props();

	// Device severity is said in words, not the gauge's colours: the gauge's
	// red/amber/green is the whole mesh's score, and a mesh can be Healthy
	// with a device worth checking.
	const devices = $derived(health.devices ?? []);
	const now = $derived(devices.filter((d) => d.band === 'red'));
	const check = $derived(devices.filter((d) => d.band === 'amber'));
	const unnamed = $derived(devices.some((d) => !d.named));
	// Open the breakdown at first when there are no devices to list.
	const factorExpert: Record<string, string> = { Airtime: EX.healthAirtimePenalty, 'Wasted airtime': EX.healthWasted, Devices: EX.healthDevices };
	let why = $state(untrack(() => !health.devices?.length));
</script>

{#snippet row(d: HealthDevice)}
	<li class="py-3">
		<div class="flex items-center gap-2.5">
			{#if d.named && d.publicKey}
				<a href="{base}/nodes/{d.publicKey}" class="text-fg hover:text-signal min-w-0 truncate font-600">{deviceLabel(d)}</a>
			{:else}
				<span class="text-fg min-w-0 truncate font-600">{deviceLabel(d)}<span class="text-fg-faint font-400">{' · not named'}</span></span>
			{/if}
			<Tooltip text={healthTips.lastHeard} expert={EX.healthLastHeard} class="ml-auto shrink-0"><span class="text-fg-faint tnum text-xs">last heard {ago(d.lastSeen)} ago</span></Tooltip>
		</div>
		{#each d.causes as c (c.code)}
			<p class="text-fg-dim mt-1 text-sm leading-snug">{c.text}</p>
		{/each}
	</li>
{/snippet}

{#snippet section(title: string, note: string, list: HealthDevice[], tip: string)}
	<h3 class="text-fg text-sm font-600"><Tooltip text={tip} expert={tip === healthTips.red ? EX.healthRed : EX.healthAmber}><span>{title} <span class="text-fg-faint tnum font-400">· {list.length}</span></span></Tooltip></h3>
	<p class="text-fg-faint text-xs">{note}</p>
	<ul class="divide-line/60 divide-y">
		{#each list as d, i (d.publicKey ?? `${title}-${i}`)}{@render row(d)}{/each}
	</ul>
{/snippet}

<Modal {onclose}>
	<div class="border-line/70 flex items-center gap-3 border-b px-5 py-4">
		<div class="min-w-0">
			<div class="label">Mesh health</div>
			<h2 class="font-display text-fg text-lg font-700">
				<Tooltip text={healthTips.band} expert={EX.healthScore}><span style="color:{bandColor(health.band)}">{health.label}</span></Tooltip> · <Tooltip text={healthTips.score} expert={EX.healthScore}><span><span class="tnum">{health.score}</span><span class="text-fg-faint text-sm">{' out of 100'}</span></span></Tooltip>
			</h2>
		</div>
		<button onclick={onclose} class="text-fg-faint hover:text-fg ml-auto p-1 text-xl leading-none" aria-label="Close">×</button>
	</div>
	<div class="min-h-0 flex-1 overflow-y-auto px-5 py-4">
		{#if now.length}
			{@render section('Causing problems now', 'Using up airtime the rest of the mesh needs.', now, healthTips.red)}
		{/if}
		{#if check.length}
			<div class={now.length ? 'mt-5' : ''}>
				{@render section('Worth checking', 'Either a problem that has stopped, or a milder one still going.', check, healthTips.amber)}
			</div>
		{/if}
		{#if !now.length && !check.length}
			<p class="text-fg-dim text-sm">No devices are causing problems right now.</p>
		{/if}
		{#if unnamed}
			<p class="text-fg-faint mt-4 text-xs leading-relaxed">
				A device is named here only after an admin has checked it. Until then it is listed by type.
			</p>
		{/if}
		<p class="text-fg-faint mt-3 text-xs leading-relaxed">
			Ridgeline can only judge what its observers hear: a device sending the same packet over and over, or advertising far
			more often than normal. Collisions and lost packets can't be seen directly.
		</p>
		<button onclick={() => (why = !why)} class="label hover:text-signal mt-4" aria-expanded={why}>{why ? '▾' : '▸'} How the score is worked out</button>
		{#if why}
			<ul class="mt-2 space-y-1.5 text-xs">
				{#each health.factors as f (f.label)}
					<li class="flex gap-2">
						<Tooltip text={healthTips.factor[f.label] ?? f.detail} expert={factorExpert[f.label] ?? ''} class="w-28 shrink-0"><span class="text-fg font-600">{f.label}</span></Tooltip>
						<span class="text-fg-dim flex-1">{f.detail}</span>
						<Tooltip text={healthTips.points} expert={EX.healthPoints} class="shrink-0"><span class="tnum {f.points ? 'text-coral' : 'text-fg-faint'}">−{f.points}</span></Tooltip>
					</li>
				{/each}
			</ul>
		{/if}
	</div>
</Modal>
