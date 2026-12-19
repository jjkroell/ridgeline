// Map markers for admin notices (node-notices.svelte.ts): a pulsing amber ring
// over the node with a "Repeating · name" label. Unlike the #sos ring, the
// ring itself takes clicks: tapping the node opens the explanation rather than
// the usual node sheet, which is the point of turning the marker on.
// DOM markers so they survive basemap/theme swaps and sit above clustered dots.
import maplibregl from 'maplibre-gl';
import type { MapNotice } from './api';
import { nodeNotices } from './node-notices.svelte';

export class NoticeRings {
	#map: maplibregl.Map;
	#markers = new Map<string, { marker: maplibregl.Marker; el: HTMLElement; label: HTMLButtonElement }>();

	constructor(map: maplibregl.Map) {
		this.#map = map;
	}

	update(list: MapNotice[]) {
		const located = list.filter((n) => n.latitude != null && n.longitude != null);
		const keep = new Set(located.map((n) => n.publicKey));
		for (const [key, m] of this.#markers) {
			if (!keep.has(key)) {
				m.marker.remove();
				this.#markers.delete(key);
			}
		}
		for (const n of located) {
			const active = !!n.repeat?.active;
			const text = `${active ? 'Repeating' : 'Was repeating'} · ${n.name.length > 22 ? n.name.slice(0, 21) + '…' : n.name}`;
			let m = this.#markers.get(n.publicKey);
			if (!m) {
				const el = document.createElement('div');
				el.className = 'notice-ring';
				const hit = document.createElement('button');
				hit.type = 'button';
				hit.className = 'notice-ring-hit';
				hit.innerHTML = '<span></span><span></span><b></b>';
				const label = document.createElement('button');
				label.type = 'button';
				label.className = 'notice-ring-label';
				el.append(hit, label);
				const key = n.publicKey;
				const open = (e: Event) => {
					// Keep the map's own click (node sheet, deselect) out of it.
					e.stopPropagation();
					nodeNotices.show(key);
				};
				hit.addEventListener('click', open);
				label.addEventListener('click', open);
				m = {
					marker: new maplibregl.Marker({ element: el, anchor: 'center' }).setLngLat([n.longitude!, n.latitude!]).addTo(this.#map),
					el,
					label
				};
				this.#markers.set(key, m);
			}
			m.marker.setLngLat([n.longitude!, n.latitude!]);
			m.label.textContent = text;
			m.el.querySelector('.notice-ring-hit')?.setAttribute('aria-label', `${n.name}: ${text} — what this means`);
			m.el.classList.toggle('notice-ring-quiet', !active);
		}
	}

	destroy() {
		this.#markers.forEach((m) => m.marker.remove());
		this.#markers.clear();
	}
}
