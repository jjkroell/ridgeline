// Basemaps for the map views. The default ("topo") is the OpenFreeMap flat
// vector style (theme-aware dark/positron) with a Joerd hillshade on top — the
// look the maps have always had. The selector lets a user switch to other free,
// key-less basemaps; the choice is persisted in basemap.svelte.ts.
import type { StyleSpecification, Map as MlMap } from 'maplibre-gl';

// Theme-aware flat vector style — also the topo/minimal base and the inset maps.
export function basemapStyleUrl(light: boolean): string {
	return light
		? 'https://tiles.openfreemap.org/styles/positron'
		: 'https://tiles.openfreemap.org/styles/dark';
}

// One selectable basemap. `themed` flags the styles that follow the UI's
// light/dark theme (the rest are fixed imagery/colour regardless of theme).
export interface BasemapOption {
	id: string;
	label: string;
	desc: string;
	themed: boolean;
}

export const BASEMAPS: BasemapOption[] = [
	{ id: 'topo', label: 'Hillshade', desc: 'Shaded terrain relief over a clean base', themed: true },
	{ id: 'minimal', label: 'Minimal', desc: 'Flat, label-light base', themed: true },
	{ id: 'muted', label: 'Muted', desc: 'Soft, low-colour map with light relief', themed: true },
	{ id: 'street', label: 'Street', desc: 'Detailed streets & places', themed: false },
	{ id: 'satellite', label: 'Satellite', desc: 'Aerial imagery', themed: false },
	{ id: 'terrain', label: 'Topographic', desc: 'Contour lines & relief', themed: false }
];

export const BASEMAP_IDS = new Set(BASEMAPS.map((b) => b.id));
export const DEFAULT_BASEMAP = 'topo';

// Minimal raster style. Glyphs are pulled from OpenFreeMap so symbol layers we
// add on top (e.g. the cluster counts) still find their font on a raster base.
function raster(tiles: string[], attribution: string, maxzoom: number): StyleSpecification {
	return {
		version: 8,
		glyphs: 'https://tiles.openfreemap.org/fonts/{fontstack}/{range}.pbf',
		sources: { base: { type: 'raster', tiles, tileSize: 256, attribution, maxzoom } },
		layers: [{ id: 'base', type: 'raster', source: 'base' }]
	} as StyleSpecification;
}

// basemapStyle resolves a basemap id (+ current theme) to a MapLibre style — a
// URL for the vector styles, or an inline raster style spec for imagery/terrain.
export function basemapStyle(id: string, light: boolean): string | StyleSpecification {
	switch (id) {
		case 'street':
			return 'https://tiles.openfreemap.org/styles/liberty';
		case 'satellite':
			return raster(
				['https://server.arcgisonline.com/ArcGIS/rest/services/World_Imagery/MapServer/tile/{z}/{y}/{x}'],
				'Imagery © <a href="https://www.esri.com" target="_blank" rel="noopener">Esri</a>, Maxar, Earthstar Geographics',
				19
			);
		case 'terrain':
			return raster(
				[
					'https://a.tile.opentopomap.org/{z}/{x}/{y}.png',
					'https://b.tile.opentopomap.org/{z}/{x}/{y}.png',
					'https://c.tile.opentopomap.org/{z}/{x}/{y}.png'
				],
				'Map data: © <a href="https://www.openstreetmap.org/copyright" target="_blank" rel="noopener">OpenStreetMap</a> contributors, SRTM | © <a href="https://opentopomap.org" target="_blank" rel="noopener">OpenTopoMap</a> (CC-BY-SA)',
				17
			);
		case 'minimal':
		case 'muted':
		case 'topo':
		default:
			return basemapStyleUrl(light);
	}
}

// The Joerd hillshade overlay only makes sense on the flat vector "topo" base;
// "minimal" is intentionally flat and the raster terrain/satellite styles carry
// their own relief.
export function basemapHasHillshade(id: string): boolean {
	return id === 'topo' || id === 'muted';
}

// "muted" is the theme-aware OpenFreeMap base recoloured toward Apple Maps:
// warm paper land, soft blue water, sage parks, pale-gold highways (light) or a
// deep-blue-and-graphite night palette (dark). Applied in place after the style
// loads, so it rides the same vector tiles as "topo".
export function basemapHasTint(id: string): boolean {
	return id === 'muted';
}

type Paint = [layer: string, prop: string, value: string];
const TINT_LIGHT: Paint[] = [
	['background', 'background-color', '#f6f3ec'],
	['water', 'fill-color', '#a9d3f2'],
	['waterway', 'line-color', '#a9d3f2'],
	['park', 'fill-color', '#d6e9c6'],
	['landuse_park', 'fill-color', '#d6e9c6'],
	['landcover_wood', 'fill-color', '#dcebcf'],
	['landuse_residential', 'fill-color', '#f0ece4'],
	['building', 'fill-color', '#e9e4da'],
	['highway_major_casing', 'line-color', '#e3ddd0'],
	['highway_motorway_casing', 'line-color', '#ebc77a'],
	['highway_motorway_inner', 'line-color', '#fbdc96'],
	['highway_motorway_bridge_inner', 'line-color', '#fbdc96']
];
const TINT_DARK: Paint[] = [
	['background', 'background-color', '#1f2124'],
	['water', 'fill-color', '#173a5e'],
	['waterway', 'line-color', '#1d4670'],
	['water_name', 'text-color', '#7fa6cf'],
	['water_name', 'text-halo-color', '#0f2640'],
	['landuse_park', 'fill-color', '#1f2b22'],
	['landcover_wood', 'fill-color', '#212b23'],
	['landuse_residential', 'fill-color', '#25272b'],
	['building', 'fill-color', '#2d3034']
];

// Idempotent: setPaintProperty raises styledata, which calls back in here, so
// bail once the background already carries the tint. Gate on the style's own
// layers, not isStyleLoaded(): that stays false while the hillshade DEM tiles
// (added just before this) are still loading, and no styledata follows when
// they finish, so the tint was never applied.
export function ensureTint(map: MlMap, light: boolean): void {
	if (!map.getLayer('background')) return;
	const paints = light ? TINT_LIGHT : TINT_DARK;
	if (map.getLayer('background') && map.getPaintProperty('background', 'background-color') === paints[0][2]) return;
	for (const [layer, prop, value] of paints) {
		// eslint-disable-next-line @typescript-eslint/no-explicit-any
		if (map.getLayer(layer)) map.setPaintProperty(layer, prop as any, value);
	}
}

// The node pages' locked inset maps are small (h-44) and have no basemap picker,
// and OpenFreeMap's "dark" style is nearly all black there: land rgb(12,12,12),
// water rgb(27,27,29), minor roads #181818, place names at 40% grey. Users on the
// dark themes reported they couldn't make anything out. This lifts it to a
// readable night palette: graphite land, clearly blue water, light roads with
// gold highways, and bright place names. Applied in place, so it rides the same
// vector tiles; layers a style lacks are skipped.
const INSET_DARK: Paint[] = [
	['background', 'background-color', '#262a30'],
	['landuse_residential', 'fill-color', '#2b2f36'],
	['landcover_wood', 'fill-color', '#25332b'],
	['landuse_park', 'fill-color', '#25332b'],
	['water', 'fill-color', '#1d4a73'],
	['waterway', 'line-color', '#2a6194'],
	['building', 'fill-color', '#33373e'],
	['building', 'fill-outline-color', '#3c414a'],
	['highway_path', 'line-color', '#4a4f58'],
	['highway_minor', 'line-color', '#575d67'],
	['highway_major_casing', 'line-color', '#3a3f47'],
	['highway_major_inner', 'line-color', '#7a818c'],
	['highway_major_subtle', 'line-color', '#6a717b'],
	['highway_motorway_casing', 'line-color', '#5c4a22'],
	['highway_motorway_inner', 'line-color', '#c9a24f'],
	['highway_motorway_subtle', 'line-color', '#a8863f'],
	['railway', 'line-color', '#4d525b'],
	['railway_minor', 'line-color', '#4d525b'],
	['water_name', 'text-color', '#a9c9ea'],
	['water_name', 'text-halo-color', '#0f2640'],
	['highway_name_other', 'text-color', '#b4bac3'],
	['highway_name_other', 'text-halo-color', '#16181c'],
	['highway_name_motorway', 'text-color', '#d8c08a'],
	...['place_other', 'place_suburb', 'place_village', 'place_town', 'place_city', 'place_city_large'].flatMap(
		(l): Paint[] => [
			[l, 'text-color', '#eceff3'],
			[l, 'text-halo-color', '#111316']
		]
	)
];

// The dark style sets every place name at 10 px, which is hard to read light on
// dark at inset size. Bump them (and the halo, so the bigger text stays crisp).
const INSET_DARK_LABEL_SIZE: [string, number][] = [
	['place_other', 12],
	['place_suburb', 12],
	['place_village', 13],
	['place_town', 14],
	['place_city', 15],
	['place_city_large', 17]
];

export function brightenDarkInset(map: MlMap): void {
	for (const [layer, prop, value] of INSET_DARK) {
		// eslint-disable-next-line @typescript-eslint/no-explicit-any
		if (map.getLayer(layer)) map.setPaintProperty(layer, prop as any, value);
	}
	for (const [layer, size] of INSET_DARK_LABEL_SIZE) {
		if (!map.getLayer(layer)) continue;
		map.setLayoutProperty(layer, 'text-size', size);
		map.setPaintProperty(layer, 'text-halo-width', 1.5);
	}
}

// MapLibre's compact AttributionControl renders expanded by default. Collapse it
// to the ⓘ button so the credits stay out of the way (still expandable on click).
// Safe to call once the control exists; it stays collapsed afterwards because
// _updateCompact only re-opens when the 'maplibregl-compact' class is absent.
export function collapseAttribution(map: { getContainer(): HTMLElement }): void {
	const el = map.getContainer().querySelector('.maplibregl-ctrl-attrib');
	el?.classList.remove('maplibregl-compact-show');
	el?.removeAttribute('open');
}
