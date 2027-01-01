// Display helpers shared across the UI.
import { serverNow } from './server-clock.svelte';

export type StatusTier = 'online' | 'idle' | 'offline' | 'unknown';
export interface NodeStatus {
	label: string;
	color: string;
	tier: StatusTier;
}

// True "alive in the mesh" status. A node is alive if it's done ANYTHING
// recently — broadcast its own advert, relayed someone else's traffic, or (when
// it runs an observer) reported to us — so we score on the most recent of them. With a ~30h recommended advert interval,
// advert recency alone is a weak signal; relay activity is the strong proof a
// node is up and working. Thresholds: Online <6h, Idle <33h (one advert cycle +
// grace), Offline beyond that.
const HOUR = 3_600_000;
type Activity = { lastSeen?: string; lastHeard?: string; lastRelayed?: string; lastObserved?: string };

/** The most recent time a node was heard — its latest advert, discover reply, relay or observer report. */
export function lastHeard(n: Activity): string | undefined {
	let best: string | undefined;
	for (const t of [n.lastSeen, n.lastHeard, n.lastRelayed, n.lastObserved]) {
		if (t && (!best || new Date(t).getTime() > new Date(best).getTime())) best = t;
	}
	return best;
}

export function nodeStatus(n: Activity): NodeStatus {
	const times: number[] = [];
	for (const t of [n.lastSeen, n.lastHeard, n.lastRelayed, n.lastObserved]) {
		if (t) {
			const ms = parseTime(t);
			if (!Number.isNaN(ms)) times.push(ms);
		}
	}
	if (!times.length) return { label: 'Unknown', color: 'var(--color-fg-faint)', tier: 'unknown' };
	const age = serverNow() - Math.max(...times);
	if (age < 6 * HOUR) return { label: 'Online', color: 'var(--color-signal)', tier: 'online' };
	if (age < 33 * HOUR) return { label: 'Idle', color: 'var(--color-amber)', tier: 'idle' };
	return { label: 'Offline', color: 'var(--color-coral)', tier: 'offline' };
}

const ROLE_COLORS: Record<string, string> = {
	Repeater: 'var(--color-role-repeater)',
	ChatNode: 'var(--color-role-companion)',
	RoomServer: 'var(--color-role-room)',
	Sensor: 'var(--color-role-sensor)',
	Observer: 'var(--color-role-observer)'
};

const ROLE_LABELS: Record<string, string> = {
	Repeater: 'Repeater',
	ChatNode: 'Companion',
	RoomServer: 'Room',
	Sensor: 'Sensor',
	Observer: 'Observer'
};

// Short payload-type labels for compact badges (feed rows, PayloadTag).
const PAYLOAD_ABBR: Record<string, string> = {
	Advert: 'Adv',
	TextMessage: 'DM',
	GroupText: 'Grp Msg',
	Request: 'Req',
	Response: 'Resp',
	Control: 'Ctrl',
	AnonRequest: 'AnonRqst'
};

export function payloadAbbr(type: string): string {
	return PAYLOAD_ABBR[type] ?? type;
}

export function roleColor(role: string): string {
	return ROLE_COLORS[role] ?? 'var(--color-fg-faint)';
}

export function roleLabel(role: string): string {
	return ROLE_LABELS[role] ?? role ?? 'Unknown';
}

/** Short form of a 64-hex public key: AB12…F9 */
export function shortKey(key: string, head = 4, tail = 2): string {
	if (!key) return '—';
	if (key.length <= head + tail) return key;
	return `${key.slice(0, head)}…${key.slice(-tail)}`;
}

/** Compact relative time, e.g. "12s", "4m", "3h", "2d". */
export function ago(iso?: string): string {
	return agoFrom(iso, serverNow());
}

/** ago() against an explicit "now", so a caller holding a reactive clock can
 *  make the label tick instead of freezing at whatever render produced it. */
export function agoFrom(iso: string | undefined, now: number): string {
	if (!iso) return '—';
	const then = parseTime(iso);
	if (Number.isNaN(then)) return '—';
	const s = Math.max(0, (now - then) / 1000);
	if (s < 60) return `${Math.floor(s)}s`;
	if (s < 3600) return `${Math.floor(s / 60)}m`;
	if (s < 86400) return `${Math.floor(s / 3600)}h`;
	return `${Math.floor(s / 86400)}d`;
}

/** Wall-clock time in the viewer's LOCAL zone, seconds precision — for feed
 *  rows you scan. (LiveGroupModal deliberately keeps its own UTC + milliseconds
 *  format: there you're comparing observers hearing one transmission, and the
 *  sub-second spread is the point.) */
export function clockTime(iso?: string): string {
	if (!iso) return '—';
	const d = new Date(iso);
	if (Number.isNaN(d.getTime())) return '—';
	return d.toLocaleTimeString(undefined, {
		hour12: false,
		hour: '2-digit',
		minute: '2-digit',
		second: '2-digit'
	});
}

/** Maps an SNR value (dB) to a color on the signal scale. */
export function snrColor(snr?: number): string {
	if (snr == null) return 'var(--color-fg-faint)';
	if (snr >= 5) return 'var(--color-lime)';
	if (snr >= -5) return 'var(--color-signal)';
	if (snr >= -12) return 'var(--color-amber)';
	return 'var(--color-coral)';
}

export function fmtSnr(snr?: number): string {
	return snr == null ? '—' : `${snr > 0 ? '+' : ''}${snr.toFixed(1)}`;
}

export function fmtNum(n: number): string {
	return n.toLocaleString('en-US');
}

/** "2.9 GB database · 45 day history" for the Overview's observations tile. */
export function dbLabel(st: { dbBytes?: number; retentionDays?: number } | null | undefined): string | undefined {
	if (!st?.dbBytes) return undefined;
	const days = st.retentionDays ? ` · ${st.retentionDays} day history` : '';
	return `${fmtBytes(st.dbBytes)} database${days}`;
}

/** A byte count in decimal units (1 kB = 1000 B), one decimal above bytes. */
export function fmtBytes(n: number): string {
	if (!Number.isFinite(n) || n <= 0) return '0 B';
	if (n < 1000) return `${Math.round(n)} B`;
	const units = ['kB', 'MB', 'GB', 'TB'];
	let v = n / 1000;
	let i = 0;
	while (v >= 1000 && i < units.length - 1) {
		v /= 1000;
		i++;
	}
	return `${v.toFixed(1)} ${units[i]}`;
}

// Observer clock-skew (median RX-time deviation, ms): tight = healthy clock,
// large = drifting. Shared by the analytics + observer views.
export function skewColor(ms?: number): string {
	if (ms == null) return 'var(--color-fg-faint)';
	const a = Math.abs(ms);
	return a < 50 ? 'var(--color-lime)' : a < 250 ? 'var(--color-amber)' : 'var(--color-coral)';
}

export function fmtSkew(ms?: number): string {
	if (ms == null) return '—';
	return (ms >= 0 ? '+' : '') + Math.round(ms) + ' ms';
}

export function fmtCoord(lat?: number, lon?: number): string {
	if (lat == null || lon == null) return '—';
	return `${lat.toFixed(4)}, ${lon.toFixed(4)}`;
}

/** "lat, lon" for pasting into a map app. Keeps the full precision an advert
 *  carries (six decimals), where fmtCoord rounds for display. */
export function coordText(lat: number, lon: number): string {
	return `${+lat.toFixed(6)}, ${+lon.toFixed(6)}`;
}

/** Format a node's "freq,bw,sf,cr" radio config as "909.000 · 62.5k · SF7 · CR5"
 *  (frequency rounded to 3 decimals). */
export function fmtRadio(r?: string): string {
	if (!r) return '—';
	const [f, b, s, c] = r.split(',');
	const parts: string[] = [];
	// Keep the trailing zeros: a radio frequency is read to 3 decimals, and
	// "909" for 909.000 looks like a different (or truncated) setting next to a
	// neighbouring "909.250".
	if (f) parts.push((+f).toFixed(3));
	if (b) parts.push(`${b}k`);
	if (s) parts.push(`SF${s}`);
	if (c) parts.push(`CR${c}`);
	return parts.join(' · ') || '—';
}

/** The mesh's one radio preset, spelled out with units for the site-wide line:
 *  "909.0,62.5,7,5" → "909.000 MHz · 62.5 kHz · SF7 · CR5". Empty in → empty out. */
export function fmtMeshRadio(r?: string): string {
	if (!r) return '';
	const [f, b, s, c] = r.split(',');
	const parts: string[] = [];
	if (f) parts.push(`${(+f).toFixed(3)} MHz`);
	if (b) parts.push(`${b} kHz`);
	if (s) parts.push(`SF${s}`);
	if (c) parts.push(`CR${c}`);
	return parts.join(' · ');
}

/** True when a timestamp is within the last 5 minutes. For an observer's
 *  Reporting/Silent use isReporting(), which trusts the server's verdict. */
export function isFresh(iso?: string): boolean {
	return !!iso && serverNow() - parseTime(iso) < 5 * 60 * 1000;
}

/** An observer's Reporting/Silent state. The server decides it against its own
 *  clock; lastSeen is only the fallback for a response from an older server. */
export function isReporting(o: { reporting?: boolean; lastSeen?: string }): boolean {
	return o.reporting ?? isFresh(o.lastSeen);
}

/** Parse a server timestamp to ms (NaN if unreadable). The API sends Go's
 *  nanosecond precision ("…:28.838232779Z"); trim the fraction to milliseconds
 *  first, since not every browser's Date parser takes more than three digits. */
export function parseTime(iso: string): number {
	return new Date(iso.replace(/(\.\d{3})\d+/, '$1')).getTime();
}

/** Summarise the user-authored data a node purge cascaded, e.g. "1 claim, 3 notes".
 *  Empty when the node carried none, so callers can append it conditionally. */
export function purgeCascade(r: {
	claims?: number;
	notes?: number;
	locations?: number;
	shares?: number;
}): string {
	const parts: string[] = [];
	const add = (n: number | undefined, one: string, many: string) => {
		if (n) parts.push(`${n} ${n === 1 ? one : many}`);
	};
	add(r.claims, 'claim', 'claims');
	add(r.notes, 'note', 'notes');
	add(r.locations, 'private location', 'private locations');
	add(r.shares, 'location share', 'location shares');
	return parts.join(', ');
}

/** Trailing note naming keys a purge left alone because they're claimed. Empty
 *  when none were skipped, so callers can append it unconditionally. */
export function skippedNote(r: { skippedClaimed?: string[] }): string {
	const n = r.skippedClaimed?.length ?? 0;
	if (!n) return '';
	return ` Left ${n} claimed node${n === 1 ? '' : 's'} untouched — a claim means the detector likely misfired; scrub by key if it really is foreign.`;
}

/** Channel time in a human unit. Airtime spans milliseconds (a short ack) to
 *  minutes (a busy repeater over 24h), so pick the unit rather than always
 *  printing one. */
export function fmtAirtime(ms: number): string {
	if (!Number.isFinite(ms) || ms <= 0) return '0 ms';
	if (ms < 1000) return `${Math.round(ms)} ms`;
	const sec = ms / 1000;
	if (sec < 90) return `${sec.toFixed(1)} s`;
	const min = sec / 60;
	if (min < 90) return `${min.toFixed(1)} min`;
	return `${(min / 60).toFixed(1)} h`;
}

/** A node's clock offset from the server, in words. Positive = node ahead.
 *  Coarse on purpose: the useful question is "is this clock roughly right",
 *  not the exact second. */
export function fmtClockDrift(sec: number): string {
	const a = Math.abs(sec);
	if (a < 2) return 'in sync';
	const dir = sec > 0 ? 'ahead' : 'behind';
	if (a < 90) return `${Math.round(a)}s ${dir}`;
	if (a < 5400) {
		const m = Math.floor(a / 60);
		const s = Math.round(a % 60);
		return s ? `${m}m ${s}s ${dir}` : `${m}m ${dir}`;
	}
	if (a < 172800) {
		const h = Math.floor(a / 3600);
		const m = Math.round((a % 3600) / 60);
		return m ? `${h}h ${m}m ${dir}` : `${h}h ${dir}`;
	}
	return `${(a / 86400).toFixed(1)} days ${dir}`;
}

/** Severity of a clock offset, for colouring. MeshCore uses advert timestamps
 *  for ordering and replay windows, so being far out is a real fault, not
 *  cosmetic. */
export function clockDriftLevel(sec: number): 'ok' | 'warn' | 'bad' {
	const a = Math.abs(sec);
	if (a < 60) return 'ok';
	if (a < 3600) return 'warn';
	return 'bad';
}
