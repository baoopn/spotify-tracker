<script lang="ts">
	import LegalPage from '#lib/components/LegalPage.svelte';
</script>

<LegalPage title="Privacy policy" path="/privacy" updated="2026-12-10">
	<p>
		This policy covers <strong>listening.baoopn.com</strong>: the public "What Bao is listening to"
		page, invite-only listen along, its public API and MCP endpoint, and its admin dashboard. The
		site is a personal project run by Bao Nguyen. Questions or requests:
		<a href="mailto:me@baoopn.com">me@baoopn.com</a>.
	</p>

	<h2>Visiting the public page</h2>
	<p>
		You don't need an account, and the site sets <strong>no cookies</strong> unless you sign in (see below).
		To count visits, the page sends a small anonymous report on each page view and when you leave it,
		containing:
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

	<h2>Listen along (invite only)</h2>
	<p>
		Invited people can hear the song Bao is playing, in sync, at <strong>/listen</strong>. For this
		the site keeps:
	</p>
	<ul>
		<li>
			<strong>Invite requests</strong>: the name, email address and optional message you enter, plus
			your country (from Cloudflare). The form is protected by Cloudflare Turnstile and limited per
			IP address; the IP is only counted for an hour and not stored with the request. Bao gets an
			email about each request and decides whether to invite you.
		</li>
		<li>
			<strong>Your listener account</strong>: your email address, your Clerk user ID, when you were
			invited, joined or removed, and when you were last seen. Invite links store only a hash of the
			link and the email address that used it.
		</li>
		<li>
			<strong>What you listen to</strong>: which songs you heard on /listen and for how long, so
			plays can be counted. Bao can see this history in the admin dashboard.
		</li>
		<li>
			<strong>Presence</strong>: while /listen is open, whether you are listening, plus your
			country, device type and browser. No IP address is kept, and this disappears 90 seconds after
			the page stops checking in.
		</li>
	</ul>
	<p>
		The audio comes from a private storage bucket through links that expire shortly after the song
		ends.
	</p>

	<h2>Sign-in and Google user data</h2>
	<p>
		Only the site owner, invited admins and invited listeners sign in, through
		<a href="https://clerk.com/legal/privacy" rel="noopener">Clerk</a> at clerk.baoopn.com, which is shared
		by all baoopn.com apps. Clerk keeps you signed in with its own session cookies, which are set only
		once you sign in. Visiting the public page never needs an account.
	</p>
	<p>
		If you choose <strong>Sign in with Google</strong>, Google shares only your
		<strong>name, email address and profile picture</strong> (the <code>openid</code>,
		<code>email</code> and <code>profile</code> scopes). They are used only to sign you in and to check
		whether you are an admin or an invited listener. Admin actions are recorded in an audit log with the
		admin's email and IP address. This data is not sold, used for advertising, or shared with anyone except
		the services below that run the site, and no other Google data is accessed.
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
		<li>
			<strong>Cloudflare</strong>: network proxy and security, the visitor country, and the
			Turnstile bot check on the listen forms.
		</li>
		<li>
			<strong>Spotify</strong>: the listening data shown is Bao's own. Album art loads from
			Spotify's servers, and playlist embeds load from open.spotify.com, so Spotify sees those
			requests.
		</li>
		<li>
			<strong>baoopn.com</strong>: the footer credit is loaded from the main baoopn.com site.
		</li>
		<li>
			<strong>Clerk</strong> and <strong>Google</strong>: sign-in for admins and listeners, and the
			invite emails (see above).
		</li>
	</ul>

	<h2>Your choices</h2>
	<p>
		The analytics hold nothing that identifies you. If you requested an invite, listened along or
		signed in as an admin and want your request, account, listening history or audit entries
		deleted, email
		<a href="mailto:me@baoopn.com">me@baoopn.com</a>. Clearing your browser's site data removes the
		saved settings.
	</p>

	<h2>Changes</h2>
	<p>If this policy changes, the new version is posted here with a new "Last updated" date.</p>
</LegalPage>
