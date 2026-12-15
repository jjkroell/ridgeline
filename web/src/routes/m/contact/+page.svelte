<script lang="ts">
	import Seo from '$lib/components/Seo.svelte';
	import ContactTabs from '$lib/components/ContactTabs.svelte';
</script>

<Seo title="Contact us" description="Questions, problems or feedback about Ridgeline? Send us a message." path="/contact" />

<div class="px-4 py-4">
	<p class="text-fg-dim mb-4 text-sm leading-relaxed">
		Something not working, or a question about the mesh? Send a message and we will get back to you
		by email. Have an idea for Ridgeline itself? Suggest a change.
	</p>
	<ContactTabs mobile />
	<p class="text-fg-faint mt-6 text-xs leading-relaxed">
		Your account’s email is used only to reply to you and is never published. See <a href="/privacy" class="text-signal">Privacy</a>.
	</p>
</div>
