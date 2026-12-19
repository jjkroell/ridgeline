import type { LiveEvent } from './api';

/**
 * Bytes a packet takes on the air. Uses the raw packet the observer reported
 * when present; otherwise rebuilds it from the parts: 1 header byte, 1 path
 * length byte, the path, the payload, plus 4 bytes of transport codes.
 */
export function packetSize(ev: LiveEvent): number {
	if (ev.raw) return Math.floor(ev.raw.length / 2);
	const path = (ev.pathHops ?? 0) * (ev.hashSize ?? 1);
	const payload = ev.payloadRaw ? Math.floor(ev.payloadRaw.length / 2) : 0;
	return 2 + path + payload + (ev.transportCodes ? 4 : 0);
}
