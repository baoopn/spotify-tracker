<script lang="ts">
	import LegalPage from '#lib/components/LegalPage.svelte';
</script>

<LegalPage title="Privacy policy" path="/privacy" updated="2026-12-10">
	<p>
		This policy covers <strong>listening.baoopn.com</strong>: the public "What Bao is listening to"
		page, its public API and MCP endpoint, and its admin dashboard. The site is a personal project
		run by Bao Nguyen. Questions or requests:
		<a href="mailto:me@baoopn.com">me@baoopn.com</a>.
	</p>

	<h2>Visiting the public page</h2>
	<p>
		You don't need an account, and the site sets <strong>no cookies</strong>. To count visits, the
		page sends a small anonymous report on each page view and when you leave it, containing:
	</p>
	<ul>
		<li>
			the page path, the referring page, your screen width, and how long the page was visible;
		</li>
		<li>
			from the request itself, the server derives your device type and browser family (from the user
			agent) and your country (from Cloudflare).
		</li>
	</ul>
	<p>
		These are stored only as hourly totals. Unique visitors are counted with a salted hash of your
		IP address and user agent that changes every UTC day, so visits can't be linked across days.
		Your IP address itself is never stored in analytics. Totals are deleted after 90 days, and the
		daily visitor hashes after 40 days. Automated browsers are not counted.
	</p>

	<h2>Settings saved in your browser</h2>
	<p>
		Your theme, colour palette, time zone, and lyrics language and layout choices are saved in your
		browser's local storage. They stay on your device and are never sent to the server.
	</p>

	<h2>Public API and MCP</h2>
	<p>
		Requests to the API and MCP endpoint are counted per route, status and response time. Unique
		clients are counted per day with a salted hash of the IP address, and the requesting origin
		(website) is recorded. These counts follow the same retention as the page analytics.
	</p>

	<h2>Server logs</h2>
	<p>
		Like most websites, the server writes request logs (time, path, status, IP address) to run the
		service, stop abuse and fix errors. They are not used for analytics or shared, and are kept only
		as long as needed for those purposes.
	</p>

	<h2>Admin sign-in and Google user data</h2>
	<p>
		Only the site owner and invited admins sign in, through
		<a href="https://clerk.com/legal/privacy" rel="noopener">Clerk</a> at clerk.baoopn.com, which is shared
		by all baoopn.com apps. Visitors never need to sign in.
	</p>
	<p>
		If you choose <strong>Sign in with Google</strong>, Google shares only your
		<strong>name, email address and profile picture</strong> (the <code>openid</code>,
		<code>email</code> and <code>profile</code> scopes). They are used only to sign you in and check whether
		you have admin access. Admin actions are recorded in an audit log with your email and IP address.
		This data is not sold, used for advertising, or shared with anyone except the services below that
		run the site, and no other Google data is accessed.
	</p>
	<p>
		The use of information received from Google APIs adheres to the
		<a href="https://developers.google.com/terms/api-services-user-data-policy" rel="noopener"
			>Google API Services User Data Policy</a
		>, including the Limited Use requirements. You can revoke access at any time in your
		<a href="https://myaccount.google.com/connections" rel="noopener">Google account settings</a>.
	</p>

	<h2>Services the site uses</h2>
	<ul>
		<li><strong>Cloudflare</strong>: network proxy and security; provides the visitor country.</li>
		<li>
			<strong>Spotify</strong>: the listening data shown is Bao's own. Album art loads from
			Spotify's servers, and playlist embeds load from open.spotify.com, so Spotify sees those
			requests.
		</li>
		<li>
			<strong>baoopn.com</strong>: the footer credit is loaded from the main baoopn.com site.
		</li>
		<li><strong>Clerk</strong> and <strong>Google</strong>: admin sign-in only (see above).</li>
	</ul>

	<h2>Your choices</h2>
	<p>
		The analytics hold nothing that identifies you. If you signed in as an admin and want your
		account data or audit entries deleted, email
		<a href="mailto:me@baoopn.com">me@baoopn.com</a>. Clearing your browser's site data removes the
		saved settings.
	</p>

	<h2>Changes</h2>
	<p>If this policy changes, the new version is posted here with a new "Last updated" date.</p>
</LegalPage>
