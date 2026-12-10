<script lang="ts">
	import { resolve } from '$app/paths';
	import LegalPage from '#lib/components/LegalPage.svelte';
</script>

<LegalPage title="Terms of use" path="/terms" updated="2026-12-10">
	<p>
		These terms cover <strong>listening.baoopn.com</strong>: the public page, its public API and MCP
		endpoint, and its admin dashboard. The site is a personal project run by Bao Nguyen. By using
		it, you agree to these terms. Contact: <a href="mailto:me@baoopn.com">me@baoopn.com</a>.
	</p>

	<h2>Using the site and API</h2>
	<ul>
		<li>
			The page, the read-only public API and the MCP endpoint are free to use for personal and
			non-commercial projects.
		</li>
		<li>
			Requests are rate-limited per client. Don't try to get around the limits, overload the
			service, or probe for vulnerabilities without permission.
		</li>
		<li>Access may be limited or blocked for anyone who misuses the service.</li>
	</ul>

	<h2>Content</h2>
	<p>
		Track, artist, album and playlist names, artwork, and lyrics belong to their respective rights
		holders. They are shown for information only, and these terms grant no rights to them. Music
		data comes from Spotify and other providers, and lyric translations are machine-generated, so
		they may contain mistakes.
	</p>
	<p>The site's source code is released under the MIT License.</p>

	<h2>Admin dashboard</h2>
	<p>
		The admin dashboard is for the site owner and invited admins only. Admin accounts are managed
		through Clerk, and an admin's access can be removed at any time.
	</p>

	<h2>No warranty</h2>
	<p>
		The site is provided "as is", without warranties of any kind. It may change, be unavailable, or
		shut down at any time. To the extent the law allows, Bao Nguyen is not liable for any loss or
		damage arising from your use of it.
	</p>

	<h2>Privacy</h2>
	<p>
		How data is handled is described in the <a href={resolve('/privacy')}>privacy policy</a>.
	</p>

	<h2>Changes</h2>
	<p>If these terms change, the new version is posted here with a new "Last updated" date.</p>
</LegalPage>
