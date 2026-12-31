// Tooltip wording for every number on the mesh health meter, shared by the
// Overview card, its details window (desktop + mobile) and the admin panel, so
// each figure is explained the same way everywhere. Keep in step with
// internal/analytics/health.go (bands, penalties) and runMeshHealth (averaging).
import type { MeshHealth } from '$lib/api';

const span = (h: MeshHealth) => (h.utilAvgHours > 1.05 ? `${h.utilAvgHours.toFixed(1).replace(/\.0$/, '')} hours` : 'hour');

export const healthTips = {
	score: 'A score out of 100 for how well the channel is coping: 100 minus points for busy airtime, airtime wasted by misbehaving devices, and the number of those devices. Worked out again every minute.',
	band: 'Healthy is 75 or more, Strained 45 to 74, Unhealthy below 45.',
	airtime: (h: MeshHealth) =>
		h.utilAvgHours > 1.05
			? `How much of the time the channel was busy, as heard by the median observer (half the observers heard more, half less), averaged over the last ${span(h)} so one busy hour doesn't swing the score. The last hour alone: ${h.utilHourPct.toFixed(1)}%. Above about 10%, packets start colliding.`
			: 'How much of the time the channel was busy in the last hour, as heard by the median observer (half the observers heard more, half less). Once Ridgeline has been running a while, the score uses the average over 3 hours, so one busy hour does not swing it. Above about 10%, packets start colliding.',
	wasted: 'Channel time the listed devices spent on extra transmissions in the last hour: repeated identical packets, advertising far too often, or flood requests on a timer.',
	devices: 'Devices whose own behaviour costs the mesh airtime. Causing problems now (red): it is happening now. Worth checking (amber): it has stopped, or a milder problem is still going.',
	red: 'Causing problems now: using up airtime the rest of the mesh needs. Each one costs 8 points, up to 40.',
	amber: 'Worth checking: a problem that has stopped, or a milder one still going. Each one costs 3 points, up to 12.',
	unnamed: 'Listed by type only on the public meter until an admin has checked the device and named it.',
	lastHeard: 'When Ridgeline last heard the traffic that put this device on the list.',
	perHour: 'Extra transmissions from this device in the last hour.',
	channelPct: 'Share of an hour of channel time those extra transmissions cost, where they were heard most.',
	factor: {
		Airtime: 'Up to 50 points: none below 6% busy, rising to 25 just under 12%, then 30 at 12% and climbing to 50 at 20%.',
		'Wasted airtime': '10 points for each 1% of channel time the listed devices wasted, up to 30.',
		Devices: '8 points for each device causing problems now (up to 40) plus 3 for each worth checking (up to 12).'
	} as Record<string, string>,
	points: 'Points taken off the score of 100 for this part.'
};
