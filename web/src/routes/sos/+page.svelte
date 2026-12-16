<script lang="ts">
	import PageHeader from '$lib/components/PageHeader.svelte';
	import SosGuide from '$lib/components/SosGuide.svelte';
	import Seo from '$lib/components/Seo.svelte';
	import { sos } from '$lib/sos.svelte';
	import { env } from '$lib/env.svelte';
	import { goto } from '$app/navigation';
	// The #sos integration has ended (31 Jan 2027): the server sends /sos to the
	// home page; this catches a visit from inside the app.
	$effect(() => {
		if (env.sosRetired) goto('/', { replaceState: true });
	});
	// The guide shows only while an admin has the emergency integration on;
	// off, the page (old /sos links land here) says so instead.
</script>
{#snippet off()}
	<div class="mx-auto max-w-3xl px-6 py-6 md:px-10">
		<section class="panel relative overflow-hidden px-5 py-5 text-sm leading-relaxed" style="border-color:color-mix(in srgb, var(--color-coral) 35%, var(--color-line))">
			<span class="bg-coral absolute inset-y-0 left-0 w-[3px]" aria-hidden="true"></span>
			<h2 class="font-display text-fg mb-2 text-base font-700">Ridgeline isn’t monitoring an emergency channel</h2>
			<p class="text-fg-dim">
				Ridgeline no longer monitors <span class="font-mono">#sos</span>: it sends no alert emails or alarms for it,
				marks no callers on the maps and keeps no list of who is monitoring. #sos still works on the mesh as an
				ordinary channel, but nobody is watching it through Ridgeline.
			</p>
			<p class="text-fg mt-3">
				In an emergency, <span class="font-700">call 911 first</span> if you have any phone or cell service. The mesh
				is not an emergency service, and nothing on it reaches emergency services by itself.
			</p>
		</section>
	</div>
{/snippet}


<Seo
	title={sos.enabled ? 'The #sos emergency channel' : 'Emergency channel'}
	description={sos.enabled
		? 'How the MeshCore #sos channel works in coastal BC: how to join and monitor it, the trigger words, and what happens to a call for help — Ridgeline alerts, emails and the auto reply.'
		: 'Ridgeline no longer monitors #sos. In an emergency, call 911.'}
	path="/sos"
/>

<PageHeader eyebrow="Guide" title={sos.enabled ? 'The #sos channel' : 'Emergency channel'}>
	{#snippet children()}
		{#if sos.enabled}<a
			href="/channels?channel=sos"
			class="border-line text-fg-dim hover:border-line-bright hover:text-fg rounded-[var(--radius)] border px-3 py-1.5 text-sm transition-colors"
			>Open #sos →</a
		>{/if}
	{/snippet}
</PageHeader>

{#if sos.enabled}
	<SosGuide />
{:else if env.loaded}
	{@render off()}
{/if}
