// Shared by the Overview meter, its device list and the admin panel.
import type { HealthDevice } from '$lib/api';
import { roleLabel } from '$lib/format';

/** Traffic-light green (themes don't all have a green token). */
export const HEALTH_GREEN = '#34c759';

export function bandColor(band: string): string {
	return band === 'red' ? 'var(--color-coral)' : band === 'amber' ? 'var(--color-amber)' : HEALTH_GREEN;
}

/** A device's name, or "A repeater (not named)" until an admin has named it. */
export function deviceLabel(d: HealthDevice): string {
	if (d.name) return d.name;
	if (d.publicKey) return d.publicKey.slice(0, 8);
	if (d.sourceHash) return `Sender ${d.sourceHash}`;
	const role = d.role ? roleLabel(d.role).toLowerCase() : 'device';
	return `A ${role}`;
}
