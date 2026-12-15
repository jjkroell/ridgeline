// A word-level before/after for showing a suggested edit: each piece is
// kept, removed or added. Plain LCS over words; paragraphs are short.
export type DiffPart = { kind: 'same' | 'del' | 'add'; text: string };

export function wordDiff(before: string, after: string): DiffPart[] {
	const a = before.split(/(\s+)/).filter((w) => w !== '');
	const b = after.split(/(\s+)/).filter((w) => w !== '');
	const n = a.length;
	const m = b.length;
	// lcs[i][j] = length of the LCS of a[i:] and b[j:]
	const lcs: number[][] = Array.from({ length: n + 1 }, () => new Array(m + 1).fill(0));
	for (let i = n - 1; i >= 0; i--)
		for (let j = m - 1; j >= 0; j--) lcs[i][j] = a[i] === b[j] ? lcs[i + 1][j + 1] + 1 : Math.max(lcs[i + 1][j], lcs[i][j + 1]);
	const out: DiffPart[] = [];
	const push = (kind: DiffPart['kind'], text: string) => {
		const last = out[out.length - 1];
		if (last && last.kind === kind) last.text += text;
		else out.push({ kind, text });
	};
	let i = 0;
	let j = 0;
	while (i < n && j < m) {
		if (a[i] === b[j]) {
			push('same', a[i]);
			i++;
			j++;
		} else if (lcs[i + 1][j] >= lcs[i][j + 1]) push('del', a[i++]);
		else push('add', b[j++]);
	}
	while (i < n) push('del', a[i++]);
	while (j < m) push('add', b[j++]);
	return out;
}
