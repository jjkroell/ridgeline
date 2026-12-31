<script lang="ts">
	import { EX } from '$lib/expert-tips';
	import Skeleton from '$lib/components/Skeleton.svelte';
	import { onMount } from 'svelte';
	import Seo from '$lib/components/Seo.svelte';
	import { api, type Observer, type ObserverCoverage } from '$lib/api';
	import { ago, fmtNum, skewColor, fmtSkew, isReporting } from '$lib/format';
	import PageHeader from '$lib/components/PageHeader.svelte';
	import Tooltip from '$lib/components/Tooltip.svelte';
	import StandbyBadge from '$lib/components/StandbyBadge.svelte';
	import ObserverSetupModal from '$lib/components/ObserverSetupModal.svelte';
	import { rightclick, observerMenu } from '$lib/mobile/context-menu.svelte';

	let observers = $state<Observer[]>([]);
	let coverage = $state<Record<string, ObserverCoverage>>({});
	let loading = $state(true);
	let showSetup = $state(false);

	async function refresh() {
		// Until a load succeeds the list is unknown, not empty: keep the skeleton.
		const [obs, mesh] = await Promise.all([api.observers(), api.meshAnalytics().catch(() => null)]);
		observers = obs;
		if (mesh) coverage = Object.fromEntries(mesh.observers.map((o) => [o.id, o]));
		loading = false;
	}
	onMount(() => {
		refresh();
		const t = setInterval(refresh, 8000);
		return () => clearInterval(t);
	});
</script>

<Seo
	title="MeshCore Observers — receive-only mesh listeners"
	description="The receive-only observer stations that feed Ridgeline's view of the MeshCore LoRa mesh across Vancouver Island and the Lower Mainland."
	path="/observers"
/>

<PageHeader
	eyebrow="Listening Posts"
	title="Observers"
	intro="Receive-only stations that report every MeshCore packet they hear to Ridgeline. Their combined view is what the maps, feed and analytics are built from."
>
	<div class="flex items-center gap-4">
		<button
			onclick={() => (showSetup = true)}
			class="border-signal/50 bg-signal/10 text-signal hover:bg-signal/20 rounded-[var(--radius)] border px-3 py-1.5 text-xs font-600 transition-colors"
			>Add an observer</button
		>
		<div class="font-mono text-fg-dim text-xs">
			<span class="text-signal tnum">{observers.length}</span>
			<span class="text-fg-faint">posts</span>
		</div>
	</div>
</PageHeader>

{#if showSetup}
	<ObserverSetupModal onclose={() => (showSetup = false)} />
{/if}

<div class="px-6 py-6 md:px-10">
	{#if loading}
		<div class="panel px-5 py-6"><Skeleton /></div>
	{:else if observers.length === 0}
		<div class="panel text-fg-faint px-5 py-12 text-center text-sm">
			No observers reporting yet.
		</div>
	{:else}
		<div class="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
			{#each observers as o, i (o.id)}
				{@const cov = coverage[o.id]}
				<!-- A quarantined observer is tinted, not just badged. The badge sits
				     in the corner of one card among twenty; the operator needs to spot
				     the problem while scanning the grid, not after reading it. -->
				<a
					href="/observers/{encodeURIComponent(o.id)}"
					use:rightclick={() => observerMenu(o, '')}
					class="panel panel-hover rise block px-5 py-4 {o.radioQuarantinedAt
						? 'border-coral/50 bg-coral/10'
						: ''}"
					style="animation-delay:{i * 40}ms"
				>
					<div class="flex items-start justify-between">
						<div class="min-w-0">
							<div class="text-fg truncate text-sm font-bold">{o.name ?? o.id}</div>
							{#if o.region}
								<div class="label mt-1">{o.region}</div>
							{/if}
						</div>
						<!-- Right column: the card's state, stacked. On standby the
						     Reporting/Silent label is misleading — the receiver IS still
						     reporting, we are just discarding it — so say Standby instead. -->
						<div class="flex shrink-0 flex-col items-end gap-1">
							{#if o.radioQuarantinedAt}
								<!-- Ranked above standby: a wrong preset is a fault to fix,
								     a stand-down is a deliberate act. Showing the offending
								     value is the point — it is what the operator has to
								     quote back to whoever runs the receiver. -->
								{#if o.radioQuarantineReason === 'no-status'}
									<!-- Not a wrong answer but no answer: this publisher streamed
									     packets for the whole grace period without once reporting
									     a radio config. Worth distinguishing — the fix is
									     different and so is the conversation. -->
									<Tooltip expert={EX.noRadioReported}
										text="Packets refused — this publisher never reported a radio config, so nothing can vouch for what it is hearing. It stays connected; nothing it sends is kept."
									>
										<span class="text-coral font-mono text-[0.6rem] font-600 tracking-wider"
											>NO RADIO REPORTED</span
										>
									</Tooltip>
								{:else}
									<Tooltip expert={EX.wrongPreset}
										text="Packets refused — this receiver reports {o.radioQuarantineRadio ||
											'a preset'}, which is not on this mesh. It stays connected; nothing it hears is kept."
									>
										<span class="text-coral font-mono text-[0.6rem] font-600 tracking-wider"
											>WRONG PRESET</span
										>
									</Tooltip>
									{#if o.radioQuarantineRadio}
										<span class="text-fg-faint font-mono text-[0.6rem]"
											>{o.radioQuarantineRadio}</span
										>
									{/if}
								{/if}
							{:else if o.standbySince}
								<StandbyBadge observer={o} compact />
							{:else}
								<span class="label {isReporting(o) ? '!text-signal' : '!text-fg-faint'}">
									{isReporting(o) ? 'Reporting' : 'Silent'}
								</span>
							{/if}
							<!-- Marks an observer that has moved to the authenticated broker.
							     Its absence is the useful signal during the migration: nothing
							     here means still on the anonymous broker. -->
							{#if o.jwtAuthAt}
								<Tooltip expert={EX.jwtAuth} text="Authenticated to the broker with its own node key — last {ago(o.jwtAuthAt)}">
									<span class="text-lime font-mono text-[0.6rem] font-600 tracking-wider">JWT AUTH</span>
								</Tooltip>
							{/if}
						</div>
					</div>
					<div class="border-line/60 mt-4 flex items-end justify-between border-t pt-3">
						<div>
							<div class="label">Packets</div>
							<div class="font-display tnum text-fg mt-1 text-2xl font-700">
								{fmtNum(o.packetCount)}
							</div>
						</div>
						<div class="text-right">
							<div class="label">Last heard</div>
							<div class="font-mono tnum text-fg-dim mt-1 text-sm">{ago(o.lastSeen)} ago</div>
						</div>
					</div>
					<div class="border-line/60 mt-3 flex items-center justify-between border-t pt-3">
						<Tooltip expert={EX.clockSkew} text="median receive-time deviation from consensus on shared packets (6h) — large = drifting clock">
							<span class="label">Clock skew</span>
						</Tooltip>
						<span class="font-mono tnum text-sm" style="color:{skewColor(cov?.clockSkewMs)}">
							{fmtSkew(cov?.clockSkewMs)}
						</span>
					</div>
				</a>
			{/each}
		</div>
	{/if}
</div>
