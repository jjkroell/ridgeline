<script lang="ts">
	import type { Snippet } from 'svelte';
	import { auth } from '$lib/auth.svelte';

	// `class` is applied to the wrapper so it can carry the layout classes of the
	// element it replaces (widths, shrink-0, etc.) and not disturb flex rows.
	// `below` opens the bubble under the anchor, for anchors near the top of
	// the window (a page header) where above would run off screen.
	// `expert` is the technical "behind the scenes" explanation, a registered-
	// user feature: signed-in users with expert tooltips on see it under the
	// general text; signed-out visitors see a line saying it is there for
	// members; signed-in users with it off see a faint line pointing to Account.
	let {
		text,
		expert = '',
		class: cls = '',
		below = false,
		children
	}: { text: string; expert?: string; class?: string; below?: boolean; children: Snippet } = $props();

	const mode = $derived(!expert ? 'none' : auth.user ? (auth.user.expertTips ? 'show' : 'hint') : auth.ready ? 'locked' : 'none');

	let show = $state(false);
	// The anchor's centre, unclamped — the edge clamp is applied at render, once
	// the bubble's real width is known.
	let pos = $state({ x: 0, top: 0, bottom: 0 });
	let bubbleW = $state(0);
	let bubbleH = $state(0);

	const MARGIN = 8;
	// Clamping against half of max-w (125px) rather than the actual width pushed
	// every tooltip in the left sidebar to x >= 133 — so a row of small controls
	// got one shared position instead of one per control. Measure, then clamp.
	// Flip under the anchor when the bubble would run off the top of the window
	// (header buttons: the Feed page's Unscoped toggle was cut off).
	const under = $derived(below || (bubbleH > 0 && pos.top - bubbleH - 9 < MARGIN));
	const half = $derived(bubbleW ? bubbleW / 2 : 0);
	const left = $derived(
		bubbleW
			? Math.min(Math.max(pos.x, half + MARGIN), window.innerWidth - half - MARGIN)
			: pos.x
	);

	// Render the bubble straight under <body>. Its `position: fixed` is otherwise
	// resolved against any ancestor with a transform (e.g. PageHeader's `rise`
	// animation), which mis-anchors it and overflows the viewport.
	function portal(node: HTMLElement) {
		document.body.appendChild(node);
		return { destroy: () => node.remove() };
	}

	function enter(e: MouseEvent) {
		const r = (e.currentTarget as HTMLElement).getBoundingClientRect();
		// Anchor on the trigger's centre. Keeping the viewport clamp out of here
		// matters because an overflowing fixed element adds a scrollbar and
		// reflows the page (~10px shift) near edge-anchored controls — but the
		// clamp can only be correct once the bubble has been measured.
		bubbleW = 0;
		bubbleH = 0;
		pos = { x: r.left + r.width / 2, top: r.top, bottom: r.bottom };
		show = true;
	}
</script>

<span class="inline-flex {cls}" onmouseenter={enter} onmouseleave={() => (show = false)} role="note">
	{@render children()}
</span>

{#if show}
	<div
		use:portal
		bind:clientWidth={bubbleW}
		bind:clientHeight={bubbleH}
		class="border-line-bright bg-ink-2 text-fg-dim pointer-events-none fixed z-[100] {mode === 'show' ? 'max-w-[340px]' : 'max-w-[250px]'} rounded-[var(--radius)] border px-2.5 py-1.5 text-xs leading-snug shadow-xl"
		style="left:{left}px;top:{under ? pos.bottom : pos.top}px;transform:translate(-50%,{under ? '9px' : 'calc(-100% - 9px)'});visibility:{bubbleW
			? 'visible'
			: 'hidden'}"
	>
		{text}
		{#if mode === 'show'}
			<span class="border-line/70 mt-1.5 block border-t pt-1.5">
				<span class="text-signal block text-[0.62rem] font-600 tracking-wider uppercase">Behind the scenes</span>
				<span class="text-fg-dim mt-0.5 block text-[0.7rem] leading-snug">{expert}</span>
			</span>
		{:else if mode === 'hint'}
			<span class="text-fg-faint mt-1.5 block text-[0.65rem]">Expert details available: turn on in Account.</span>
		{:else if mode === 'locked'}
			<span class="text-fg-faint mt-1.5 block text-[0.65rem]">🔒 Sign in for the technical details behind this.</span>
		{/if}
		<span
			class="bg-ink-2 border-line-bright absolute left-1/2 h-2 w-2 -translate-x-1/2 rotate-45 {under
				? 'bottom-full -mb-[5px] border-t border-l'
				: 'top-full -mt-[5px] border-r border-b'}"
		></span>
	</div>
{/if}
