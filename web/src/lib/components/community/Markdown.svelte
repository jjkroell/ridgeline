<!--
  Server-rendered Markdown (internal/community/markdown.go is the XSS boundary:
  raw HTML escaped, dangerous URLs dropped, images turned into links).
  [[node:PREFIX]] arrives as a link to /nodes/PREFIX; here it is upgraded to the
  node's full key and name when the prefix matches exactly one known node.
-->
<script lang="ts" module>
	import { api, type Node } from '$lib/api';
	// One node list per page load, shared by every Markdown block on the page.
	let nodesP: Promise<Node[]> | null = null;
	function nodes(): Promise<Node[]> {
		nodesP ??= api.nodes().catch(() => {
			nodesP = null;
			return [];
		});
		return nodesP;
	}
</script>

<script lang="ts">
	interface Props {
		html: string;
		compact?: boolean;
	}
	let { html, compact = false }: Props = $props();
	let el = $state<HTMLDivElement>();

	$effect(() => {
		html; // re-run when the content changes
		const root = el;
		if (!root) return;
		const links = [...root.querySelectorAll<HTMLAnchorElement>('a[href^="/nodes/"]')].filter((a) => {
			const k = a.getAttribute('href')!.slice(7);
			return /^[0-9A-F]{2,63}$/.test(k);
		});
		if (!links.length) return;
		nodes().then((list) => {
			for (const a of links) {
				const prefix = a.getAttribute('href')!.slice(7);
				const hits = list.filter((n) => n.publicKey.startsWith(prefix));
				if (hits.length === 1) {
					const n = hits[0];
					a.setAttribute('href', `/nodes/${n.publicKey}`);
					if (a.textContent === prefix) a.textContent = n.name || prefix;
					a.classList.add('md-node');
					a.title = `${n.name || 'Node'} · ${n.role} · ${n.publicKey.slice(0, 8)}`;
				} else {
					a.setAttribute('href', '/nodes');
					a.classList.add('md-node-missing');
					a.title = hits.length ? `${hits.length} nodes start with ${prefix}` : `No known node starts with ${prefix}`;
				}
			}
		});
	});
</script>

<div bind:this={el} class="md" class:md-compact={compact}>
	<!-- eslint-disable-next-line svelte/no-at-html-tags -- sanitised server-side -->
	{@html html}
</div>

<style>
	.md {
		color: var(--color-fg-dim);
		line-height: 1.65;
		overflow-wrap: anywhere;
	}
	.md :global(> * + *) {
		margin-top: 0.85rem;
	}
	.md-compact :global(> * + *) {
		margin-top: 0.55rem;
	}
	.md :global(h1),
	.md :global(h2),
	.md :global(h3),
	.md :global(h4) {
		color: var(--color-fg);
		font-family: var(--font-display);
		font-weight: 700;
		line-height: 1.25;
		scroll-margin-top: 1.5rem;
	}
	.md :global(h1) {
		font-size: 1.5rem;
		margin-top: 1.75rem;
	}
	.md :global(h2) {
		font-size: 1.25rem;
		margin-top: 1.75rem;
		padding-top: 1rem;
		border-top: 1px solid var(--color-line);
	}
	.md :global(h3) {
		font-size: 1.05rem;
		margin-top: 1.4rem;
	}
	.md :global(> :first-child) {
		margin-top: 0;
		padding-top: 0;
		border-top: 0;
	}
	.md :global(strong) {
		color: var(--color-fg);
		font-weight: 600;
	}
	.md :global(a) {
		color: var(--color-signal);
		text-decoration: underline;
		text-underline-offset: 2px;
		text-decoration-thickness: 1px;
	}
	.md :global(a.md-node) {
		text-decoration: none;
		border: 1px solid color-mix(in srgb, var(--color-signal) 40%, transparent);
		background: color-mix(in srgb, var(--color-signal) 10%, transparent);
		border-radius: 999px;
		padding: 0 0.5em;
		font-weight: 600;
		white-space: nowrap;
	}
	.md :global(a.md-node-missing) {
		color: var(--color-fg-faint);
		text-decoration-style: dashed;
	}
	.md :global(ul) {
		list-style: disc;
		padding-left: 1.4rem;
	}
	.md :global(ol) {
		list-style: decimal;
		padding-left: 1.4rem;
	}
	.md :global(li + li) {
		margin-top: 0.25rem;
	}
	/* Task-list boxes: plain checkboxes, not the site's toggle-switch style. */
	.md :global(li > input[type='checkbox']) {
		all: revert;
		margin-right: 0.4rem;
		vertical-align: middle;
		accent-color: var(--color-signal);
	}
	.md :global(li:has(> input[type='checkbox'])) {
		list-style: none;
		margin-left: -1.2rem;
	}
	.md :global(blockquote) {
		border-left: 3px solid var(--color-line-bright, var(--color-line));
		padding-left: 0.9rem;
		color: var(--color-fg-faint);
	}
	.md :global(code) {
		font-family: var(--font-mono, ui-monospace, monospace);
		font-size: 0.88em;
		background: var(--color-ink-2);
		border-radius: 4px;
		padding: 0.1em 0.35em;
	}
	.md :global(pre) {
		background: var(--color-ink-2);
		border-radius: var(--radius);
		padding: 0.75rem 0.9rem;
		overflow-x: auto;
	}
	.md :global(pre code) {
		background: none;
		padding: 0;
	}
	.md :global(table) {
		border-collapse: collapse;
		font-size: 0.92em;
		display: block;
		overflow-x: auto;
	}
	.md :global(th),
	.md :global(td) {
		border: 1px solid var(--color-line);
		padding: 0.35rem 0.65rem;
		text-align: left;
	}
	.md :global(th) {
		color: var(--color-fg);
		font-weight: 600;
	}
	.md :global(hr) {
		border: 0;
		border-top: 1px solid var(--color-line);
	}
</style>
