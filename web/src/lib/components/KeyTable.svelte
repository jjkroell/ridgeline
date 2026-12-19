<script lang="ts">
	// Every node's public key beside its 1-, 2- and 3-byte hash IDs, name and
	// last advert, in one table. For reading packet paths: a hop is the first
	// bytes of a relay's key, so this is the lookup from hop to node. Download
	// gives the same rows as CSV or JSON for people running their own analysis.
	import { onMount } from 'svelte';
	import { api, type Node } from '$lib/api';
	import { ago } from '$lib/format';
	import { isPathNode } from '$lib/hash-ids';
	import RoleBadge from '$lib/components/RoleBadge.svelte';

	let { compact = false }: { compact?: boolean } = $props();

	let nodes = $state<Node[]>([]);
	let loading = $state(true);
	let failed = $state(false);
	let query = $state('');
	let pathOnly = $state(true);
	type SortCol = 'key' | 'name' | 'role' | 'advert' | 'location';
	let sort = $state<SortCol>('key');
	let desc = $state(false);
	// Which heading was clicked: four headings all sort by the key.
	let sortHead = $state('1-byte');
	// Click a heading to sort by it; click again to reverse. Last advert opens
	// newest first, everything else A→Z.
	function sortBy(col: SortCol, head: string) {
		sortHead = head;
		if (sort === col) desc = !desc;
		else {
			sort = col;
			desc = col === 'advert';
		}
	}
	let copied = $state<string | null>(null);

	onMount(async () => {
		try {
			nodes = await api.nodes();
		} catch {
			failed = true;
		} finally {
			loading = false;
		}
	});

	const pool = $derived(pathOnly ? nodes.filter(isPathNode) : nodes);

	// How many relaying nodes share each 1-byte ID: a 1-byte hop could be any of them.
	const shared1 = $derived.by(() => {
		const m = new Map<string, number>();
		for (const n of nodes) if (isPathNode(n)) m.set(id(n, 1), (m.get(id(n, 1)) ?? 0) + 1);
		return m;
	});

	// A hop is the START of a key, so keys match by prefix only; names anywhere.
	const matches = (n: Node, q: string) => n.publicKey.startsWith(q) || (n.name ?? '').toUpperCase().includes(q);
	// Companions the search would find but the Repeaters & rooms view hides.
	const hiddenMatches = $derived.by(() => {
		const q = query.trim().toUpperCase();
		return q && pathOnly ? nodes.filter((n) => !isPathNode(n) && matches(n, q)).length : 0;
	});

	const rows = $derived.by(() => {
		const q = query.trim().toUpperCase();
		let list = pool;
		if (q) list = list.filter((n) => matches(n, q));
		// Key matches come first, then name matches.
		const tier = (n: Node) => (!q || n.publicKey.startsWith(q) ? 0 : 1);
		// The value each column sorts on; null always sorts last, either direction.
		const val = (n: Node): string | number | null => {
			switch (sort) {
				case 'name': return n.name ? n.name.toLocaleLowerCase() : null;
				case 'role': return n.role;
				case 'advert': return n.lastAdvert ?? null;
				case 'location': return located(n) ? n.latitude! : null;
				default: return n.publicKey;
			}
		};
		const by = (a: Node, b: Node) => {
			const va = val(a), vb = val(b);
			if (va === null || vb === null) return va === vb ? 0 : va === null ? 1 : -1;
			const c = typeof va === 'number' ? va - (vb as number) : va.localeCompare(vb as string);
			return (desc ? -c : c) || a.publicKey.localeCompare(b.publicKey);
		};
		return [...list].sort((a, b) => tier(a) - tier(b) || by(a, b));
	});

	function id(n: Node, bytes: number): string {
		return n.publicKey.slice(0, bytes * 2).toUpperCase();
	}
	function located(n: Node): boolean {
		return n.hasLocation && !n.gpsSuspect && !(n.latitude === 0 && n.longitude === 0) && n.latitude != null;
	}
	function where(n: Node): string {
		return located(n) ? `${n.latitude!.toFixed(4)}, ${n.longitude!.toFixed(4)}` : '';
	}
	const nodeHref = (n: Node) => `${compact ? '/m' : ''}/nodes/${n.publicKey}`;

	async function copy(text: string) {
		try {
			await navigator.clipboard.writeText(text);
			copied = text;
			setTimeout(() => (copied === text ? (copied = null) : null), 1500);
		} catch {
			/* clipboard blocked */
		}
	}

	function record(n: Node) {
		return {
			id1: id(n, 1),
			id2: id(n, 2),
			id3: id(n, 3),
			publicKey: n.publicKey,
			name: n.name ?? '',
			role: n.role,
			lastAdvert: n.lastAdvert ?? '',
			lastHeard: n.lastHeard ?? '',
			firstSeen: n.firstSeen,
			latitude: located(n) ? n.latitude! : null,
			longitude: located(n) ? n.longitude! : null,
			hashSize: n.hashSize || null
		};
	}
	function download(kind: 'csv' | 'json') {
		const recs = rows.map(record);
		let body: string;
		if (kind === 'json') body = JSON.stringify(recs, null, 1);
		else {
			const cols = Object.keys(recs[0] ?? record(nodes[0]));
			const cell = (v: unknown) => {
				const s = v == null ? '' : String(v);
				return /[",\n]/.test(s) ? `"${s.replace(/"/g, '""')}"` : s;
			};
			body = [cols.join(','), ...recs.map((r) => cols.map((c) => cell(r[c as keyof typeof r])).join(','))].join('\n');
		}
		const blob = new Blob([body], { type: kind === 'json' ? 'application/json' : 'text/csv' });
		const a = document.createElement('a');
		a.href = URL.createObjectURL(blob);
		a.download = `meshcore-keys-${new Date().toISOString().slice(0, 10)}.${kind}`;
		a.click();
		setTimeout(() => URL.revokeObjectURL(a.href), 1000);
	}
</script>

<div class={compact ? 'px-4 py-4' : 'px-6 py-6 md:px-10'}>
	<div class="flex flex-wrap items-center gap-2">
		<input
			type="search"
			bind:value={query}
			placeholder="Hash ID, key or name"
			autocapitalize="characters"
			spellcheck="false"
			class="border-line bg-panel text-fg placeholder:text-fg-faint focus:border-signal min-w-0 flex-1 rounded-[var(--radius)] border px-3 py-1.5 font-mono text-sm outline-none {compact
				? 'basis-full'
				: 'max-w-xs'}"
		/>
		<div class="border-line flex overflow-hidden rounded-[var(--radius)] border font-mono text-xs">
			<button
				class="px-2.5 py-1.5 {pathOnly ? 'bg-signal/15 text-signal' : 'text-fg-dim hover:text-fg'}"
				onclick={() => (pathOnly = true)}>Repeaters &amp; rooms</button
			>
			<button
				class="border-line border-l px-2.5 py-1.5 {!pathOnly ? 'bg-signal/15 text-signal' : 'text-fg-dim hover:text-fg'}"
				onclick={() => (pathOnly = false)}>All nodes</button
			>
		</div>
		{#if compact}
		<label class="text-fg-dim flex items-center gap-1.5 font-mono text-xs">
			Sort
			<select bind:value={sort} onchange={() => (desc = sort === 'advert')} class="border-line bg-panel text-fg rounded-[var(--radius)] border px-2 py-1.5 text-xs">
				<option value="key">Key</option>
				<option value="name">Name</option>
				<option value="role">Role</option>
				<option value="advert">Last advert</option>
				<option value="location">Location (south → north)</option>
			</select>
			<button
				onclick={() => (desc = !desc)}
				title="Reverse the order"
				aria-label="Reverse the order"
				class="border-line text-fg-dim hover:text-fg rounded-[var(--radius)] border px-2 py-1.5">{desc ? '↓' : '↑'}</button
			>
		</label>
		{/if}
		<div class="flex gap-1.5 {compact ? '' : 'ml-auto'}">
			<button
				onclick={() => download('csv')}
				disabled={!rows.length}
				class="border-line text-fg-dim hover:border-line-bright hover:text-fg rounded-[var(--radius)] border px-2.5 py-1.5 font-mono text-xs disabled:opacity-40"
				>Download CSV</button
			>
			<button
				onclick={() => download('json')}
				disabled={!rows.length}
				class="border-line text-fg-dim hover:border-line-bright hover:text-fg rounded-[var(--radius)] border px-2.5 py-1.5 font-mono text-xs disabled:opacity-40"
				>JSON</button
			>
		</div>
	</div>

	<p class="text-fg-faint mt-2 font-mono text-[0.68rem] leading-relaxed">
		{#if loading}Loading…{:else if failed}Couldn't load the node list. Try again in a moment.{:else}
			{rows.length}{query ? ` of ${pool.length}` : ''}
			{pathOnly ? 'repeaters and room servers' : 'nodes'}. A path hop is the first 1, 2 or 3 bytes of the relay's key.
			A node drops off about a week after it was last heard (advertising or relaying). Companions never appear in paths.
		{/if}
	</p>
	{#if hiddenMatches}
		<p class="text-fg-dim mt-1 font-mono text-[0.68rem]">
			{hiddenMatches} companion{hiddenMatches === 1 ? '' : 's'} also match{hiddenMatches === 1 ? 'es' : ''} — companions don't relay, so they can't be a path hop.
			<button class="text-signal hover:underline" onclick={() => (pathOnly = false)}>Show all nodes</button>
		</p>
	{/if}

	{#if !loading && !failed}
		{#if compact}
			<div class="mt-3 flex flex-col gap-2">
				{#each rows as n (n.publicKey)}
					<div class="border-line/60 bg-panel rounded-2xl border px-4 py-3">
						<div class="flex items-center gap-2">
							<span class="text-signal font-mono text-sm font-700">{id(n, 1)}</span>
							<span class="text-fg-dim font-mono text-xs">{id(n, 2)} · {id(n, 3)}</span>
							{#if (shared1.get(id(n, 1)) ?? 0) > 1}
								<span class="text-amber font-mono text-[0.6rem]">×{shared1.get(id(n, 1))}</span>
							{/if}
							<span class="ml-auto"><RoleBadge role={n.role} /></span>
						</div>
						<a href={nodeHref(n)} class="text-fg mt-1 block truncate text-sm font-600">{n.name || 'Unnamed'}</a>
						<button
							onclick={() => copy(n.publicKey)}
							class="text-fg-faint mt-1 block w-full text-left font-mono text-[0.6rem] break-all"
							>{copied === n.publicKey ? 'Copied' : n.publicKey}</button
						>
						<div class="text-fg-faint mt-1 font-mono text-[0.62rem]">
							advert {n.lastAdvert ? `${ago(n.lastAdvert)} ago` : '—'}{#if located(n)} · {where(n)}{/if}
						</div>
					</div>
				{/each}
			</div>
		{:else}
			{#snippet th(label: string, col: SortCol)}
				<th class="px-3 py-2" aria-sort={sortHead === label ? (desc ? 'descending' : 'ascending') : 'none'}>
					<button
						onclick={() => sortBy(col, label)}
						class="hover:text-fg inline-flex items-center gap-1 uppercase {sortHead === label ? 'text-signal' : ''}"
						>{label}<span class="w-2 text-[0.6rem]">{sortHead === label ? (desc ? '▼' : '▲') : ''}</span></button
					>
				</th>
			{/snippet}
			<div class="panel mt-3 overflow-x-auto">
				<table class="w-full text-sm">
					<thead>
						<tr class="border-line text-fg-faint border-b text-left font-mono text-[0.65rem] tracking-wider uppercase">
							{@render th('1-byte', 'key')}
							{@render th('2-byte', 'key')}
							{@render th('3-byte', 'key')}
							{@render th('Name', 'name')}
							{@render th('Role', 'role')}
							{@render th('Last advert', 'advert')}
							{@render th('Location', 'location')}
							{@render th('Public key', 'key')}
						</tr>
					</thead>
					<tbody>
						{#each rows as n (n.publicKey)}
							{@const dup = shared1.get(id(n, 1)) ?? 0}
							<tr class="border-line/50 hover:bg-line/20 border-b last:border-0">
								<td class="px-3 py-1.5 font-mono whitespace-nowrap">
									<span class="text-signal font-700">{id(n, 1)}</span>
									{#if dup > 1}<span class="text-amber ml-1 text-[0.65rem]" title="{dup} repeaters and room servers share this 1-byte ID">×{dup}</span>{/if}
								</td>
								<td class="text-fg-dim px-3 py-1.5 font-mono">{id(n, 2)}</td>
								<td class="text-fg-dim px-3 py-1.5 font-mono">{id(n, 3)}</td>
								<td class="max-w-[16rem] truncate px-3 py-1.5">
									<a href={nodeHref(n)} class="text-fg hover:text-signal">{n.name || 'Unnamed'}</a>
								</td>
								<td class="px-3 py-1.5"><RoleBadge role={n.role} /></td>
								<td class="text-fg-dim px-3 py-1.5 font-mono text-xs whitespace-nowrap" title={n.lastAdvert ?? ''}>
									{n.lastAdvert ? `${ago(n.lastAdvert)} ago` : '—'}
								</td>
								<td class="text-fg-faint px-3 py-1.5 font-mono text-xs whitespace-nowrap">{where(n) || '—'}</td>
								<td class="px-3 py-1.5">
									<button
										onclick={() => copy(n.publicKey)}
										title="Copy the full key"
										class="text-fg-faint hover:text-fg font-mono text-xs whitespace-nowrap"
										>{copied === n.publicKey ? 'Copied' : `${n.publicKey.slice(0, 16)}…`}</button
									>
								</td>
							</tr>
						{/each}
					</tbody>
				</table>
			</div>
		{/if}
	{/if}
</div>
