// What a repeater's voltage readings say about its battery. Voltage follows the
// sun every day, so anything longer than a day has to cancel that swing out
// before it says whether the battery is gaining or losing overall.
import type { NodeTelemetryPoint } from '$lib/api';

const HOUR = 3_600_000;
const DAY = 24 * HOUR;

interface Reading {
	t: number;
	mv: number;
}

/** Readings with a battery voltage, oldest first (0 mV = mains powered). */
function readings(points: NodeTelemetryPoint[]): Reading[] {
	return points
		.filter((p) => p.batteryMv != null && p.batteryMv > 0)
		.map((p) => ({ t: Date.parse(p.recordedAt), mv: p.batteryMv! }))
		.filter((r) => Number.isFinite(r.t))
		.sort((a, b) => a.t - b.t);
}

/** Hours between the first and last battery reading. */
export function batterySpanHours(points: NodeTelemetryPoint[]): number {
	const r = readings(points);
	return r.length ? (r[r.length - 1].t - r[0].t) / HOUR : 0;
}

/** Average change in mV per day, or null with under two days of readings.
 *  Each reading is compared with the one nearest to 24 h earlier (within an
 *  hour), so day is set against day and night against night. A straight-line
 *  fit would read a few days' solar swing as a trend. */
export function batteryPerDay(points: NodeTelemetryPoint[]): number | null {
	const r = readings(points);
	if (r.length < 2 || r[r.length - 1].t - r[0].t < 2 * DAY) return null;
	let sum = 0;
	let pairs = 0;
	let j = 0;
	for (const now of r) {
		const want = now.t - DAY;
		while (j + 1 < r.length && Math.abs(r[j + 1].t - want) <= Math.abs(r[j].t - want)) j++;
		if (Math.abs(r[j].t - want) > HOUR) continue;
		sum += now.mv - r[j].mv;
		pairs++;
	}
	return pairs >= 4 ? sum / pairs : null;
}

export interface DailyLow {
	at: number; // when the lowest reading was taken (ms)
	mv: number;
}

/** The lowest reading of each day, in the viewer's own time zone. A day counts
 *  only once it has readings from before 6 am and from 9 am on: the low comes
 *  around sunrise, and a day that missed it would look better than it was. */
export function dailyLows(points: NodeTelemetryPoint[]): DailyLow[] {
	const days = new Map<string, { low: Reading; night: boolean; morning: boolean }>();
	for (const r of readings(points)) {
		const d = new Date(r.t);
		const key = `${d.getFullYear()}-${d.getMonth()}-${d.getDate()}`;
		const day = days.get(key) ?? { low: r, night: false, morning: false };
		if (r.mv < day.low.mv) day.low = r;
		if (d.getHours() < 6) day.night = true;
		if (d.getHours() >= 9) day.morning = true;
		days.set(key, day);
	}
	return [...days.values()].filter((d) => d.night && d.morning).map((d) => ({ at: d.low.t, mv: d.low.mv }));
}
