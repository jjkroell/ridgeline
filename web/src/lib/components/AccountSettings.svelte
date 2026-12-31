<script lang="ts">
	// Self-service account settings — display name, email, and password — shared by
	// the desktop (/account) and mobile (/m/account) account pages so the two stay
	// in parity. All mutations go through the auth store; `compact` tightens the
	// padding for the mobile layout.
	import { auth } from '$lib/auth.svelte';
	import { authApi } from '$lib/api';
	import SosMonitorToggle from './SosMonitorToggle.svelte';
	import { sos } from '$lib/sos.svelte';

	let { compact = false }: { compact?: boolean } = $props();
	const pad = $derived(compact ? 'px-4 py-4' : 'px-5 py-4');

	const u = $derived(auth.user);

	// Display name
	let dn = $state(auth.user?.displayName ?? '');
	let dnMsg = $state('');
	let dnBusy = $state(false);
	async function saveName() {
		dnBusy = true;
		dnMsg = '';
		try {
			await auth.updateDisplayName(dn.trim());
			dnMsg = 'Saved.';
		} catch (e) {
			dnMsg = String((e as Error).message ?? e);
		} finally {
			dnBusy = false;
		}
	}

	// #sos alert emails (opt-in)
	let sosBusy = $state(false);
	let sosMsg = $state('');
	let expertBusy = $state(false);
	let expertMsg = $state('');
	async function toggleExpert(e: Event) {
		const box = e.currentTarget as HTMLInputElement;
		expertBusy = true;
		expertMsg = '';
		try {
			await auth.setExpertTips(box.checked);
			expertMsg = box.checked ? 'On. Tooltips now include how each figure is worked out.' : 'Off.';
		} catch (err) {
			box.checked = !box.checked;
			expertMsg = String((err as Error).message ?? err);
		} finally {
			expertBusy = false;
		}
	}

	async function toggleSOS(e: Event) {
		const box = e.currentTarget as HTMLInputElement;
		sosBusy = true;
		sosMsg = '';
		try {
			await auth.setSOSAlerts(box.checked);
			sosMsg = box.checked ? 'On — you’ll get an email when someone calls for help on #sos.' : 'Off.';
		} catch (err) {
			box.checked = !box.checked;
			sosMsg = String((err as Error).message ?? err);
		} finally {
			sosBusy = false;
		}
	}

	async function toggleSOSTests(e: Event) {
		const box = e.currentTarget as HTMLInputElement;
		sosBusy = true;
		sosMsg = '';
		try {
			await auth.setSOSAlertTests(box.checked);
			sosMsg = box.checked ? 'Test messages included.' : 'Test messages left out.';
		} catch (err) {
			box.checked = !box.checked;
			sosMsg = String((err as Error).message ?? err);
		} finally {
			sosBusy = false;
		}
	}

	// Email
	let newEmail = $state('');
	let emailPw = $state('');
	let emailMsg = $state('');
	let emailErr = $state('');
	let emailBusy = $state(false);
	async function saveEmail() {
		emailBusy = true;
		emailErr = '';
		emailMsg = '';
		try {
			await auth.changeEmail(emailPw, newEmail.trim());
			newEmail = '';
			emailPw = '';
			emailMsg = auth.user?.emailVerified
				? 'Email updated.'
				: 'Check your new inbox for a confirmation link.';
		} catch (e) {
			emailErr = String((e as Error).message ?? e);
		} finally {
			emailBusy = false;
		}
	}

	// Password
	const MIN_PW = 8;
	let curPw = $state('');
	let newPw = $state('');
	let newPw2 = $state('');
	let pwMsg = $state('');
	let pwErr = $state('');
	let pwBusy = $state(false);
	const pwLongEnough = $derived(newPw.length >= MIN_PW);
	const pwMatch = $derived(newPw2.length > 0 && newPw === newPw2);
	const pwReady = $derived(!!curPw && pwLongEnough && pwMatch);
	async function savePassword() {
		pwErr = '';
		pwMsg = '';
		if (!pwMatch) {
			pwErr = 'New passwords do not match.';
			return;
		}
		pwBusy = true;
		try {
			await auth.changePassword(curPw, newPw);
			curPw = '';
			newPw = '';
			newPw2 = '';
			pwMsg = 'Password changed.';
		} catch (e) {
			pwErr = String((e as Error).message ?? e);
		} finally {
			pwBusy = false;
		}
	}

	// Resend the verification email (shown when the address is unconfirmed).
	let resendMsg = $state('');
	async function resendVerification() {
		if (!auth.user) return;
		resendMsg = '';
		await authApi.resendVerification(auth.user.email);
		resendMsg = 'Sent — check your inbox.';
	}

	const inputCls =
		'border-line bg-ink-2 text-fg focus:border-signal w-full rounded-[var(--radius)] border px-3 py-2 text-sm outline-none';
	const btnCls =
		'bg-signal/15 text-signal border-signal/40 hover:bg-signal/25 self-start rounded-[var(--radius)] border px-4 py-2 text-sm font-600 transition-colors disabled:opacity-50';
</script>

<div class="divide-line/60 divide-y">
	<!-- Display name -->
	<form onsubmit={(e) => (e.preventDefault(), saveName())} class={pad}>
		<label class="label normal-case text-fg-dim mb-1.5 block" for="acct-dn">Display name</label>
		<div class="flex flex-wrap items-center gap-2">
			<input
				id="acct-dn"
				bind:value={dn}
				maxlength="64"
				placeholder="Your name or handle"
				autocomplete="nickname"
				class="min-w-0 flex-1 {inputCls}"
			/>
			<button type="submit" disabled={dnBusy || dn.trim() === (u?.displayName ?? '')} class={btnCls}
				>{dnBusy ? 'Saving…' : 'Save'}</button
			>
		</div>
		<p class="text-fg-faint mt-1.5 text-xs">Shown on your public notes and as the owner of nodes you claim.</p>
		{#if dnMsg}<p class="text-signal mt-1.5 text-xs">{dnMsg}</p>{/if}
	</form>

	<!-- Expert tooltips (target of /account#expert-tips): a members' feature. -->
	<div id="expert-tips" class="scroll-mt-20 {pad}">
		<label class="flex cursor-pointer items-start gap-3" for="acct-expert">
			<input
				id="acct-expert"
				type="checkbox"
				checked={u?.expertTips ?? false}
				disabled={expertBusy}
				onchange={toggleExpert}
				class="accent-signal mt-0.5 h-4 w-4 shrink-0"
			/>
			<span class="min-w-0">
				<span class="text-fg block text-sm font-600">Expert tooltips</span>
				<span class="text-fg-faint mt-0.5 block text-xs leading-relaxed">
					Adds a “Behind the scenes” section to tooltips across Ridgeline: how each figure is worked out — the
					formula, the time window, the thresholds and what can throw it off. The everyday explanation stays on top.
				</span>
			</span>
		</label>
		{#if expertMsg}<p class="text-signal mt-1.5 pl-7 text-xs">{expertMsg}</p>{/if}
	</div>

	<!-- #sos alert emails (target of /account#sos-alerts) and the monitoring
	     list: only while an admin has the emergency integration switched on. -->
	{#if sos.enabled}
	<div id="sos-alerts" class="scroll-mt-20 {pad}">
		<label class="flex cursor-pointer items-start gap-3" for="acct-sos">
			<input
				id="acct-sos"
				type="checkbox"
				checked={u?.sosAlerts ?? false}
				disabled={sosBusy || !u?.emailVerified}
				onchange={toggleSOS}
				class="accent-coral mt-0.5 h-4 w-4 shrink-0"
			/>
			<span class="min-w-0">
				<span class="text-fg block text-sm font-600">Email me about #sos alerts</span>
				<span class="text-fg-faint mt-0.5 block text-xs leading-relaxed">
					When Ridgeline hears an emergency word on #sos — sos, emergency, mayday, 911, threat, life, “need help” or
					“help me” — it emails you the message. Messages that arrive close together come in one email, and
					after an email there’s a gap of at least 10 minutes before the next.
					{#if u && !u.emailVerified}<span class="text-amber">Confirm your email address first.</span>{/if}
				</span>
			</span>
		</label>
		{#if u?.sosAlerts}
			<label class="mt-2.5 flex cursor-pointer items-start gap-3 pl-7" for="acct-sos-tests">
				<input
					id="acct-sos-tests"
					type="checkbox"
					checked={u?.sosAlertTests ?? false}
					disabled={sosBusy}
					onchange={toggleSOSTests}
					class="accent-coral mt-0.5 h-4 w-4 shrink-0"
				/>
				<span class="min-w-0">
					<span class="text-fg block text-sm font-600">Include test messages</span>
					<span class="text-fg-faint mt-0.5 block text-xs leading-relaxed">
						Also email me when the message says it's a test — “sos test”, “testing” — like the ones people send
						to try #sos. Off: only real calls.
					</span>
				</span>
			</label>
		{/if}
		{#if sosMsg}<p class="text-signal mt-1.5 pl-7 text-xs">{sosMsg}</p>{/if}
	</div>

	<!-- The public #sos monitoring list (target of /account#sos-monitor) -->
	<div id="sos-monitor" class="scroll-mt-20 {pad}">
		<SosMonitorToggle mobile={compact} />
	</div>
	{/if}

	<!-- Email -->
	<form onsubmit={(e) => (e.preventDefault(), saveEmail())} class={pad}>
		<label class="label normal-case text-fg-dim mb-1.5 block" for="acct-email">Email</label>
		<p class="text-fg-faint mb-2 text-xs">
			Current: <span class="text-fg-dim break-all">{u?.email}</span>. Changing it requires
			re-confirming the new address.
			{#if u && !u.emailVerified}
				<button type="button" onclick={resendVerification} class="text-signal hover:underline"
					>Resend confirmation</button
				>{#if resendMsg}<span class="text-signal"> {resendMsg}</span>{/if}
			{/if}
		</p>
		<div class="flex flex-col gap-2">
			<input
				id="acct-email"
				type="email"
				bind:value={newEmail}
				placeholder="new@email.com"
				autocomplete="email"
				class={inputCls}
			/>
			<input
				type="password"
				bind:value={emailPw}
				placeholder="current password"
				autocomplete="current-password"
				class={inputCls}
			/>
			<button type="submit" disabled={emailBusy || !newEmail.trim() || !emailPw} class={btnCls}
				>{emailBusy ? 'Updating…' : 'Change email'}</button
			>
		</div>
		{#if emailErr}<p class="text-coral mt-2 text-xs">{emailErr}</p>{/if}
		{#if emailMsg}<p class="text-signal mt-2 text-xs">{emailMsg}</p>{/if}
	</form>

	<!-- Password -->
	<form onsubmit={(e) => (e.preventDefault(), savePassword())} class={pad}>
		<label class="label normal-case text-fg-dim mb-1.5 block" for="acct-pw">Password</label>
		<div class="flex flex-col gap-2">
			<input
				id="acct-pw"
				type="password"
				bind:value={curPw}
				placeholder="current password"
				autocomplete="current-password"
				class={inputCls}
			/>
			<input
				type="password"
				bind:value={newPw}
				placeholder="new password (at least 8 characters)"
				minlength={MIN_PW}
				autocomplete="new-password"
				class={inputCls}
			/>
			{#if newPw.length > 0}
				<span class="text-fg-faint -mt-1 text-xs tnum">
					{newPw.length} character{newPw.length === 1 ? '' : 's'}{pwLongEnough
						? ''
						: ` — ${MIN_PW - newPw.length} more to reach ${MIN_PW}`}
				</span>
			{/if}
			<input
				type="password"
				bind:value={newPw2}
				placeholder="confirm new password"
				autocomplete="new-password"
				class={inputCls}
			/>
			{#if newPw2.length > 0}
				<span class="-mt-1 text-xs {pwMatch ? 'text-signal' : 'text-coral'}">
					{pwMatch ? '✓ Passwords match' : '✗ Passwords do not match'}
				</span>
			{/if}
			<button type="submit" disabled={pwBusy || !pwReady} class={btnCls}
				>{pwBusy ? 'Changing…' : 'Change password'}</button
			>
		</div>
		{#if pwErr}<p class="text-coral mt-2 text-xs">{pwErr}</p>{/if}
		{#if pwMsg}<p class="text-signal mt-2 text-xs">{pwMsg}</p>{/if}
	</form>
</div>
