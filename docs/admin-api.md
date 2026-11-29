# Admin API contract

The admin dashboard is a SvelteKit SPA served by the API at **`/admin`** (same
origin). Its backend lives under **`/admin/api`**. All bodies are JSON
(`Content-Type: application/json`); timestamps are RFC 3339 UTC strings.

## Conventions

### Authentication (Clerk)

- Sign-in is handled by **Clerk** in the SPA (`@clerk/clerk-js`, or a
  maintained Svelte 5 wrapper such as `svelte-clerk`). The publishable key is
  NOT baked into the build: the SPA fetches it at startup from the public
  endpoint `GET /admin/api/config` → `{ "clerk_publishable_key": "pk_…", "version": "…" }`.
- Every `/admin/api` request (except `/config` and `/spotify/callback`) sends
  **`Authorization: Bearer <token>`** where the token is
  `await clerk.session.getToken()` (fetch a fresh one per request; Clerk caches
  it). No cookies or CSRF tokens are used by the admin API.
- The API verifies the JWT (Clerk JWKS) and then checks an allow-list of
  Clerk user IDs / emails configured on the server.
  - Missing/invalid token → `401 {"error":{"code":"unauthorized",…}}` → SPA shows Clerk sign-in.
  - Valid Clerk user but not allowed → `403 {"error":{"code":"forbidden",…}}` →
    SPA shows an "access denied" screen with a sign-out button.

### Errors

```json
{ "error": { "code": "invalid_request", "message": "human readable", "fields": { "port": "must be 1..65535" } } }
```
`fields` is optional (validation errors, HTTP 422 `validation_failed`).
Upstream failures answer `503`, never `502`: the production proxy replaces
502 bodies with an HTML error page.

### Lists

```json
{ "data": [ … ], "total": 1234, "next_cursor": "…" }
```
`total` for offset lists, `next_cursor` for cursor lists.

### Shared shapes

```ts
type Artist = { id: string; name: string; uri?: string; external_url?: string;
                image_url?: string    // profile image (i.scdn.co), filled in the background
                genres?: string[] }   // detail only; absent when Spotify lists none or not looked up yet
type Album  = { id: string; name: string; release_date?: string; cover_image_url?: string; uri?: string; external_url?: string
                album_type?: "album" | "single" | "compilation"; total_tracks?: number
                release_date_precision?: "year" | "month" | "day"
                upc?: string; copyrights?: Copyright[]  // detail only
                details_fetched_at?: string }           // admin detail only: last GET /albums/{id}
type Copyright = { text: string; type: "C" | "P" | string }  // C copyright, P sound recording
type TrackView = { id: string; name: string; uri?: string; isrc?: string; duration_ms: number; explicit: boolean;
                   external_url?: string; track_number?: number; disc_number?: number
                   album?: Album; artists: Artist[] }
type NowPlaying = { is_playing: boolean; progress_ms: number | null; fetched_at: string
                    changed_at: string | null  // Spotify's last state change (play, pause, seek, skip)
                    track: TrackView | null }
type EnrichmentStatus = "pending" | "enriched" | "unavailable" | "failed"
type AudioFeatures = { acousticness, danceability, energy, instrumentalness, liveness, loudness,
                       speechiness, tempo, valence: number | null; key, mode, time_signature: number | null }
type Genre = { root: string; sub: string[] }
```

Every metadata field is optional, and each one may be missing on its own.
The fields marked "detail only" (`genres`, `upc`, `copyrights`) are filled
only by the track detail endpoints (`GET /admin/api/tracks/{id}`,
`GET /api/v1/tracks/{id}` and the MCP tools `track_details` and
`admin_track`). Lists leave them out. `details_fetched_at` is admin only:
`GET /admin/api/tracks/{id}` and `admin_track` return it, the public
endpoint and `track_details` do not.

`NowPlaying` is the same on the public API (`GET /api/v1/now-playing`, the
SSE stream) and the MCP `now_playing` tool. `changed_at` is Spotify's
`timestamp`, the time of the last playback state change (RFC 3339 UTC), or
null when Spotify sent none: a new value for the same track means the owner
played, paused, resumed or seeked.

---

## Auth

| Method | Path | Body | Response |
|---|---|---|---|
| GET | `/admin/api/config` | – (public) | `{ "clerk_publishable_key": "pk_…", "version": "…" }` |
| GET | `/admin/api/auth/me` | – | `200 { "user": { "id", "email", "name", "image_url" } }`, `401`, or `403` |

Sign-out is done client-side with Clerk (`clerk.signOut()`).

## Overview

`GET /admin/api/overview`

```json
{
  "now_playing": NowPlaying | null,
  "summary_all": Summary, "summary_7d": Summary,
  "enrichment": { "pending": 0, "enriched": 0, "unavailable": 0, "failed": 0 },
  "lyrics_missing": 0,
  "spotify": SpotifyStatus,
  "services": [
    { "name": "api",      "status": "ok" | "degraded" | "down", "last_seen_at": "…", "detail": "…" },
    { "name": "poller",   "status": "…", "last_seen_at": "…", "detail": "last poll ok / error text" },
    { "name": "enricher", "status": "…", "last_seen_at": "…", "detail": "…" },
    { "name": "postgres", "status": "…" }, { "name": "redis", "status": "…" }
  ],
  "version": "1.2.3",
  "up_next": UpNext | null,
  "listen_storage": ListenStorage | null
}
```
`Summary = { total_plays, unique_tracks, unique_artists, listening_ms, first_played_at, last_played_at, enriched_tracks }`.

`lyrics_missing` counts the tracks with no lyrics to show: never looked up
(no lyrics row, or a `pending` one), `not_found` or `error`. It uses the same
condition as `GET /admin/api/tracks?lyrics=missing`, which lists them.

`up_next` is the private list of the next tracks of the Spotify queue, written by
queue prefetch (null when nothing is queued, prefetch is off, or Redis fails;
the overview never fails because of it). It is not on the public API.

```ts
type UpNext = {
  fetched_at: string;     // when the poller read the queue
  for_track_id: string;   // the song playing then
  items: { position: number; track_id: string; name: string; duration_ms: number;
    artists: { id: string; name: string }[]; album_name: string; cover_image_url: string }[];
};
```

`listen_storage` sums up the listen-along audio files (one query over
`track_audio` and the history). It is null when listen along or the S3
storage is off, and null on an error (logged): the overview never fails
because of it.

```ts
type ListenStorage = {
  files: number; total_bytes: number;              // recorded audio files
  tracks_played: number;                           // distinct tracks in the history
  tracks_with_audio: number;                       // of those, with a file
  plays_30d: number; plays_30d_with_audio: number; // the owner's plays in the last 30 days, and of tracks with a file
  last_sync_at: string | null; last_error: string | null; sync_interval_s: number;
  added_7d: number;                                // files first seen in the last 7 days
};
```

## Spotify

```ts
type SpotifyStatus = {
  connected: boolean            // a refresh token is stored
  source: "env" | "dashboard"   // where the current token came from
  authorized_at: string | null
  expires_at: string | null     // authorized_at + lifetime_days
  days_left: number | null
  lifetime_days: number         // 180
  scopes: string[]
  redirect_uri: string          // must be registered in the Spotify dashboard
  client_id: string             // public identifier, shown for convenience
  last_refresh_at: string | null
  last_error: string | null     // e.g. invalid_grant
  account: { id: string; display_name: string } | null
}
```

| Method | Path | Body | Response |
|---|---|---|---|
| GET | `/admin/api/spotify` | – | `SpotifyStatus` |
| POST | `/admin/api/spotify/authorize` | – | `{ "url": "https://accounts.spotify.com/authorize?..." }` — SPA sets `window.location.href = url`. |
| GET | `/admin/api/spotify/callback` | (Spotify redirect) | 302 → `/admin/settings/spotify?result=success` or `?result=error&message=…` |
| POST | `/admin/api/spotify/test` | – | `{ "ok": true, "status": 200 \| 204, "now_playing": NowPlaying \| null }` or `{ "ok": false, "error": "…" }` |

## Player

Controls the owner's Spotify player (Premium; the token needs
`user-modify-playback-state`). Not served on the MCP read-only handler.

```ts
type PlayerTrack = { id: string; uri: string; name: string; duration_ms: number; explicit: boolean;
  artists: { id: string; name: string }[]; album_name: string; cover_image_url: string; external_url: string };
type Device = { id: string; name: string; type: string; volume_percent: number | null;
  supports_volume: boolean; is_active: boolean; is_private_session: boolean; is_restricted: boolean };
type PlaybackState = { is_playing: boolean; progress_ms: number; shuffle_state: boolean;
  repeat_state: "off" | "track" | "context"; device: Device | null;
  context: { type: string; uri: string } | null;
  currently_playing_type: string;   // "track", "episode", "ad", "unknown"
  item: PlayerTrack | null;         // null unless a track is loaded
  disallows: Record<string, true> };  // e.g. { pausing: true }
type Player = { connected: boolean; can_control: boolean;
  state: PlaybackState | null;      // null: no active device
  devices: Device[] | null;         // null when Spotify refused the list
  queue: PlayerTrack[] | null };    // the next 20 tracks; null when Spotify refused it
```

| Method | Path | Body | Response |
|---|---|---|---|
| GET | `/admin/api/player?parts=state,devices,queue` | – | `Player` with only the parts asked for (default all); the SPA polls `state` every 5 s and `devices,queue` every 25 s |
| GET | `/admin/api/player/search?q=&limit=` | – | `{ data: PlayerTrack[] }` (limit 1–10, default 8) |
| POST | `/admin/api/player/play` | `{ device_id?, uris?: string[], context_uri?, offset_position?, offset_uri?, position_ms? }` (empty resumes) | `{ ok: true }` |
| POST | `/admin/api/player/pause` \| `next` \| `previous` | `{ device_id? }` or empty | `{ ok: true }` |
| POST | `/admin/api/player/seek` | `{ position_ms, device_id? }` | `{ ok: true }` |
| POST | `/admin/api/player/volume` | `{ volume_percent: 0–100, device_id? }` | `{ ok: true }` |
| POST | `/admin/api/player/shuffle` | `{ state: boolean, device_id? }` | `{ ok: true }` |
| POST | `/admin/api/player/repeat` | `{ state: "off" \| "track" \| "context", device_id? }` | `{ ok: true }` |
| POST | `/admin/api/player/transfer` | `{ device_id, play?: boolean }` (false keeps the playing state) | `{ ok: true }` |
| POST | `/admin/api/player/queue` | `{ uri, device_id? }` (track id or URI) | `{ ok: true }` |

Every command Spotify was asked to run is audited as `player.<command>`,
with `"error": <code>` when it failed (invalid requests are not). Errors: 409
`missing_scope` (re-authorize Spotify; also when Spotify answers 403
"Insufficient client scope"), 409 `spotify_not_connected` (also when Spotify
rejects the token after a refresh), 409
`no_active_device` ("Open Spotify on a device first"), 403 `premium_required`,
403 `player_restricted` (the device or context disallows it), 404 `not_found`,
422 `validation_failed`, 429 `rate_limited` (with `Retry-After`), 502
`spotify_error`. On `GET /player`, a rate limit on any part fails the
request so the SPA backs off for `Retry-After`. The SPA does not treat the player 403 codes as a sign-out.
Spotify's API cannot remove or reorder queue items.

## Email / SMTP settings

```ts
type EmailSettings = {
  host: string; port: number; username: string; from: string
  alert_to: string[]
  password_set: boolean
  enabled: boolean          // host, from and alert_to are all set
  expiry_alert_days: number[]  // e.g. [14, 7, 3, 1]
  updated_at: string | null
}
```

| Method | Path | Body | Response |
|---|---|---|---|
| GET | `/admin/api/settings/email` | – | `EmailSettings` |
| PUT | `/admin/api/settings/email` | `{ host, port, username, from, alert_to: string[], expiry_alert_days: number[], password?: string }` — omit `password` to keep, `""` to clear | `EmailSettings`; `422` with `fields` |
| POST | `/admin/api/settings/email/test` | `{ "to"?: string }` (defaults to alert_to) | `{ "ok": true }` or `{ "ok": false, "error": "…" }` |

## MCP settings

Settings → MCP in the dashboard: the remote MCP endpoint (`/mcp`, see
[architecture.md](architecture.md#mcp-server)) and its admin access token.
Only the token's SHA-256 is stored; the token itself is in the `POST` response
only. None of these routes are reachable through MCP.

```ts
type McpTool = { name: string; description: string }
type McpSettings = {
  enabled: boolean                 // MCP_ENABLED
  endpoint_url: string             // PUBLIC_URL + "/mcp"
  admin_tools_enabled: boolean     // default true
  token: { configured: true; prefix: string  // first 8 chars, e.g. "stm_AbCd"
           created_at: string | null; last_used_at: string | null } | null
  env_token_configured: boolean    // MCP_ADMIN_TOKEN is set (also valid)
  rate_limit_per_minute: number    // MCP_RATE_LIMIT_PER_MINUTE, 0 = off
  public_tools: McpTool[]
  admin_tools: McpTool[]
}
```

| Method | Path | Body | Response |
|---|---|---|---|
| GET | `/admin/api/mcp` | – | `McpSettings` |
| PUT | `/admin/api/mcp` | `{ "admin_tools_enabled": boolean }` (required) | `McpSettings`; `422` when missing |
| POST | `/admin/api/mcp/token` | – | `{ "token": "stm_…", "prefix": "stm_AbCd", "created_at": "…" }`. Replaces any existing token (rotate). |
| DELETE | `/admin/api/mcp/token` | – | `McpSettings` (`token: null`); revoking when there is none is a no-op |

`last_used_at` is updated at most once per 5 minutes. When admin tools are
off, a valid token gets the public tools only (a wrong token is still 401).

Audit actions: `mcp.settings_updated` (`admin_tools_enabled`),
`mcp.token_generated` (`prefix`, `rotated`), `mcp.token_revoked` (`prefix`).
The token is never logged or audited.

## Listeners

The Listeners page manages who may listen along at `/listen` (see
[architecture.md](architecture.md#listen-along)). Inviting someone without a
Clerk account creates a Clerk invitation; its link lands on `listen_url`. The
email is our own template over SMTP, or Clerk's email when SMTP is off or
fails (see [Invite email](#invite-email)). Someone who already has an account
gets no invitation: they sign in at `/listen` (and get the template with a
plain link when SMTP works).
The `listeners` table decides access, so a revoke takes effect on the
listener's next request. None of these routes are reachable through MCP.

```ts
type Listener = {
  id: number
  email: string                       // lower case
  status: "invited" | "active" | "revoked"
  clerk_user_id: string | null
  has_account: boolean                // clerk_user_id is set
  invited_by: string                  // the admin's email
  invited_at: string
  accepted_at: string | null          // first signed-in request
  revoked_at: string | null
  last_seen_at: string | null         // updated at most every 5 minutes
}
```

| Method | Path | Body | Response |
|---|---|---|---|
| GET | `/admin/api/listeners` | – | `{ data: Listener[], listen_enabled: boolean, audio_configured: boolean, listen_url: string }`: active, then invited, then revoked, newest invitation first (at most 500) |
| POST | `/admin/api/listeners` | `{ "email": string }` | `201 { data: Listener, invitation_sent: boolean, email_via: EmailVia }` |
| POST | `/admin/api/listeners/{id}/resend` | – | `{ data: Listener, email_via: EmailVia }`: revokes the old Clerk invitation and sends a new one; someone who has an account by now is bound to it and gets a plain link instead |
| POST | `/admin/api/listeners/{id}/revoke` | – | `{ data: Listener, clerk_cleanup: "ok" \| "failed" \| "skipped" }` |
| POST | `/admin/api/listeners/{id}/regrant` | – | `{ data: Listener, invitation_sent: boolean, email_via: EmailVia }`: brings a revoked listener back on the same row |
| GET | `/admin/api/listeners/{id}/history?limit=&cursor=` | – | `{ data: ListenPlay[], next_cursor: string \| null }`: the listener's counted plays (any status, revoked too), newest first; `limit` 1 to 100, default 50 |
| GET | `/admin/api/listeners/live` | – | `{ data: LivePresence[] }`: who is on `/listen` right now (presence lasts 90 s after the last ping), listening first, then following, then idle, each by `since`; revoked listeners are left out |

`EmailVia = "smtp" | "clerk" | "none"`: how the invite email went out.
`invitation_sent` is `false` for an existing account, and when no email went
out (`none`: SMTP failed and the invitation could not be replaced; use Resend).

`listen_enabled` mirrors `LISTEN_ENABLED`, `audio_configured` reports whether
the S3 settings are complete, and `listen_url` is `PUBLIC_URL + "/listen"`.

Invite requests from `/listen` (see
[architecture.md](architecture.md#listen-along)):

```ts
type JoinRequest = {
  id: number; name: string; email: string; message: string | null
  status: "pending" | "invited" | "dismissed"
  country: string | null              // from Cloudflare; no IP is stored
  created_at: string; updated_at: string
  decided_at: string | null; decided_by: string | null
  already_listener: boolean           // a live listener has this email
}
```

| Method | Path | Body | Response |
|---|---|---|---|
| GET | `/admin/api/listeners/requests?status=pending\|dismissed\|all` | – | `{ data: JoinRequest[], pending: number }`, newest first (at most 200); default `pending`; `400 invalid_status` otherwise |
| POST | `/admin/api/listeners/requests/{id}/invite` | – | `201 { data: Listener, invitation_sent, email_via, request: JoinRequest }`: the same steps and errors as `POST /admin/api/listeners`, then the request is `invited`. When the email is already a listener: `200` with that listener, `invitation_sent: false`, `email_via: "none"`, and the request marked `invited`. `409 not_pending`, `404 not_found` |
| POST | `/admin/api/listeners/requests/{id}/dismiss` | – | `{ request: JoinRequest }`; `409 not_pending`, `404 not_found` |

`GET /admin/api/listeners` also returns `pending_requests` (a count for the
badge).

### Invite links

An invite link lets one person in with any email they choose, within 7 days
(see [architecture.md](architecture.md#invite-links) for what a claim may do).

```ts
type Link = {
  id: number
  label: string | null                // up to 80 characters
  listener_id: number | null          // the pending listener it is for, or made by its first claim
  email: string | null                // what the last claim gave; unproven until "used"
  status: "open" | "claimed" | "used" | "cancelled" | "expired"
  created_by: string; created_at: string; expires_at: string; used_at: string | null
}
```

| Method | Path | Body | Response |
|---|---|---|---|
| POST | `/admin/api/listeners/links` | `{ "label"?: string, "listener_id"?: number }` | `201 { data: Link, url: string }`. `url` is shown once and cannot be read again. With `listener_id` (an `invited` listener) earlier open links of it are cancelled |
| GET | `/admin/api/listeners/links` | – | `{ data: Link[] }`, newest first (at most 200) |
| POST | `/admin/api/listeners/links/{id}/cancel` | – | `{ data: Link }` |

Errors: `422 validation_failed` with `fields.label`; `404 not_found`;
`409 not_pending` (the listener is not `invited`); `409 was_revoked` (its email
or account has a revoked row, so no claim could succeed); `409 too_many_links` (50
links are open or claimed); `409 not_open` (cancelling a link that ended).
Cancelling a claimed link ends its pending access; after acceptance it
changes nothing.

### Invite email

| Method | Path | Body | Response |
|---|---|---|---|
| GET | `/admin/api/listeners/email-template` | – | `InviteEmail` |
| PUT | `/admin/api/listeners/email-template` | `{ subject, heading, message, button }` | `InviteEmail` |
| DELETE | `/admin/api/listeners/email-template` | – | `InviteEmail` (the default) |
| POST | `/admin/api/listeners/email-template/preview` | `{ subject, heading, message, button }` | `{ subject, html, text }` with sample values and a dummy link; saves nothing |
| POST | `/admin/api/listeners/email-template/test` | `{ subject, heading, message, button }`, or no body for the saved template | `{ "ok": true }` or `{ "ok": false, "error": "…" }`: sent to the signed-in admin only |

`InviteEmail = { subject, heading, message, button, is_default: boolean, smtp_configured: boolean }`.
All four are plain text, 1 to 120, 120, 2000 and 40 characters; control
characters are dropped (`message` keeps line breaks; each line is a
paragraph). `{email}` and `{site}` are filled in; any other `{...}` is `422
validation_failed` on that field. `smtp_configured` needs only an SMTP host
and a sender. Test: at most 10 per hour per admin (`429 rate_limited`,
refused input counts); `409 no_email` when the admin's account has none.

```ts
type ListenPlay = {
  id: number
  listened_at: string                 // when the play started
  last_heard_at: string
  heard_ms: number
  track: { id: string; name: string; duration_ms: number; explicit: boolean; external_url?: string
           artists: { id: string; name: string }[]; album_name: string; cover_image_url: string }
}
```

`next_cursor` is opaque: pass it back as `cursor` for the next page.

```ts
type LivePresence = {
  listener_id: number
  email: string
  state: "listening" | "following" | "idle"
  country: string | null              // ISO 3166-1 alpha-2 from Cloudflare, null when unknown
  device: string                      // mobile | desktop, as in page stats
  browser: string                     // Chrome, Safari, Firefox, Edge, Opera, Other
  since: string                       // first seen while the presence lived
  updated_at: string
  track: { id: string; name: string; artists: { id: string; name: string }[] } | null
}
```

No IP address is stored or returned. Reading the list is not audited.

Errors:

- History: `404 not_found` for an unknown listener; `400 invalid_limit`,
  `400 invalid_cursor`. Reading a history is not audited.
- Invite: `422 validation_failed` with `fields.email` "must be a valid email
  address" (a bare address, at most 254 characters); `409 listener_exists`
  when a live row has this email (checked before Clerk is called);
  `409 clerk_rejected` when Clerk refuses the request (its first message);
  `503 clerk_unavailable` on a network error, 5xx or 429 from Clerk.
- Resend: `404 not_found`; `409 not_pending` when the row is not `invited`;
  `409 no_invitation` ("This person already has an account. Ask them to sign
  in at /listen.") for a row bound to an account; `409 was_revoked` when the
  email came from a link and the person was revoked before; `409
  listener_exists` when the account is another listener; `409 clerk_rejected` /
  `503 clerk_unavailable` as above.
- Revoke: `404 not_found`; `409 already_revoked`. The row is revoked first;
  then a pending invitation is revoked in Clerk and the `listener` role is
  removed from the Clerk user (an admin's role is never touched).
  `clerk_cleanup` is `failed` when one of those Clerk calls failed (the
  revoke still holds), `skipped` when there was nothing to clean up.
- Re-grant: `404 not_found`; `409 not_revoked`; `409 listener_exists` when a
  live row has the email or the Clerk user; `409 clerk_rejected` /
  `503 clerk_unavailable`. An accepted person whose account Clerk still has is
  `active` at once, with no email. Anyone else is `invited` again, like an
  invite: a fresh invitation, or the existing account (the row's own one when
  it was never accepted, else one found by email) with no invitation. The
  row's old invite links end. The listener role is set only on an account
  with no role.
- `{id}` must be a positive integer, else `404 not_found`.

An existing account gets the Clerk role `listener` only when it has no role.
Inviting a revoked email again creates a new row; Re-grant keeps the row and
its history. An invite link never lets a revoked person back in.

Audit actions: `listener.requested` (`id`; the actor is the requester's
email; only for a new request), `listener.request_invited` (`id`, `email`,
plus the usual `listener.invited`), `listener.request_dismissed` (`id`,
`email`), `listener.invited` (`id`, `email`, `existing_account`),
`listener.resent` (`id`, `email`), `listener.revoked` (`id`, `email`,
`clerk_cleanup`), `listener.regranted` (`id`, `email`), `listener.link_created`
and `listener.link_cancelled` (`id`, `label`, `listener_id`),
`listener.unused_account_deleting` and `listener.unused_account_deleted`
(`clerk_user_id`, `email`; actor `system`; only with
`LISTEN_DELETE_UNUSED_ACCOUNTS=true`),
`listener.link_claimed` (`id`, `listener_id`; the actor is the claimed,
unproven email), `settings.invite_email.updated` (`subject`),
`settings.invite_email.reset`, `settings.invite_email.tested` (`ok`),
`listener.accepted` (`id`, `email`, `clerk_user_id`; the
actor is the listener's email). Link tokens and invitation URLs are never
audited. Refused listeners are logged, not audited.

## Audio files

The Listen → Audio files page lists the listen-along audio files recorded
from the bucket (see [architecture.md](architecture.md#listen-along)). None of
these routes are reachable through MCP.

```ts
type AudioTrack = { id: string; name: string; duration_ms: number; artists: { id: string; name: string }[]
                    album_name: string; cover_image_url: string }
type AudioFile = {
  track_id: string; ext: string; size_bytes: number; content_type: string | null
  last_modified: string | null          // from the bucket
  first_seen_at: string
  track: AudioTrack | null              // null when the track is not in the catalog
  owner_plays: number                   // the owner's plays of the track
}
```

| Method | Path | Body | Response |
|---|---|---|---|
| GET | `/admin/api/listen/audio?q=&limit=&offset=` | – | `{ data: AudioFile[], total, summary: { files, total_bytes, tracks_in_catalog, last_sync_at, last_error, sync_interval_s } }`: newest `last_modified` first; `q` searches the track and artist names; `limit` 1 to 100, default 50 |
| GET | `/admin/api/listen/audio/missing?q=&limit=&offset=` | – | `{ data: [{ track: AudioTrack, owner_plays, last_played_at }], total }`: the owner's most-played tracks (all time) with no file; `q` searches like the `q` of `GET /admin/api/tracks` (track, album or artist name, ISRC, or a Spotify ID, URI or URL, ignoring accents and case), and `total` counts the matches |
| POST | `/admin/api/listen/audio/sync` | – | `{ files, added, removed, took_ms }` after a sync (at most 60 s) |
| GET | `/admin/api/listen/audio/status?ids=<id>,<id>…` | – | `{ data: { "<id>": { available: boolean, ext: string \| null, size_bytes: number \| null } }, listen_enabled, audio_configured }`: whether each track can be listened along; 1 to 50 Spotify track IDs (duplicates ignored), else `400 invalid_ids` |

`last_sync_at` is the last attempt and `last_error` its error (`null` when it
worked); both are `null` before the first sync. `sync_interval_s` is
`LISTEN_AUDIO_SYNC_INTERVAL` in seconds (`0` = off).

Sync errors: `409 sync_running` (a sync runs on some replica),
`429 rate_limited` (less than 30 s since the last one), `503
storage_unconfigured` (listen along or S3 is off), `503 sync_failed` (the
bucket could not be listed; no rows changed). Audit action:
`listen.audio_synced` (`files`, `added`, `removed`, or `error`).

The status route reads `track_audio` in one query. For the first ID (the
song playing now) with no row it also asks the bucket (the cached HEAD
lookups of `/listen/audio`), so a file uploaded since the last sync shows at
once; `size_bytes` is then null. After a storage error the bucket is not
asked again for 30 s. It never signs or returns a URL, and is not
audited. With listen along or the S3 storage off, every track is
`available: false`. When the bucket check fails, the track is also
`available: false` (the error is logged). The track drawer of the Tracks page
uses this route too, with that track as the only ID, so the drawer may find a
file that has no record yet.

The Missing tab (`/listen/audio/missing`) lists only songs the owner has
played. The audio filter of the Tracks page covers every track in the
catalog, so the two totals differ. For that filter, `has_audio` and
`audio_state`, see `GET /admin/api/tracks` in [Data](#data).

## Data

| Method | Path | Query | Response |
|---|---|---|---|
| GET | `/admin/api/history` | `limit` (1–100, default 50), `cursor`, `q` (track/artist/album name or Spotify ID/link search) | `{ data: HistoryEntry[], next_cursor }`, `HistoryEntry = { id, played_at, updated_at, replay_count, track: TrackView }` |
| GET | `/admin/api/tracks` | `q`, `status` (EnrichmentStatus), `lyrics` (LyricsFilter), `audio` (`has`\|`missing`), `sort` (`plays`\|`last_played`\|`name`\|`created`), `order` (`asc`\|`desc`), `limit`, `offset` | `{ data: TrackRow[], total, audio_state: "off"\|"not_synced"\|"ready" }`, `TrackRow = { track: TrackView, plays, last_played: string\|null, enrichment_status: EnrichmentStatus, lyrics_status: LyricsStatus, lyrics_synced: boolean, created_at, has_audio: boolean }`; `400 invalid_status`, `400 invalid_lyrics`, `400 invalid_audio` for unknown values |
| GET | `/admin/api/tracks/{id}` | – | `TrackAdminDetail = TrackView & { plays, last_played, created_at, enrichment: { status, source, attempts, last_error, next_attempt_at, enriched_at, features: AudioFeatures, genres: Genre[] } \| null }` |
| GET | `/admin/api/tracks/{id}/lyrics` | `synced` (`true`\|`false`, default false) | `TrackLyrics` (see [Lyrics](#lyrics)) |
| GET | `/admin/api/lyrics/translation-queue` | – | `TranslationQueue` (see [Lyrics](#lyrics)) |
| POST | `/admin/api/tracks/{id}/translation/requeue` | – | `202 { queued: true }`; `404 no_lyrics` when the track has no found lyrics |
| GET | `/admin/api/lyrics/queue` | – | `LyricsQueue` (see [Lyrics](#lyrics)) |
| PUT | `/admin/api/tracks/{id}/lyrics` | body `ManualLyricsInput` | `200 TrackLyrics` (with the synced text); `400 invalid_lrc` with per-line `lines`, `400 invalid_lyrics`, `400 too_large`, `400 invalid_body`; `413 too_large` (body over 1 MiB); `404 not_found` (see [Manual lyrics](#manual-lyrics)) |
| DELETE | `/admin/api/tracks/{id}/lyrics/manual` | – | `200 TrackLyrics & { message }` (`message` says whether an LRCLIB lookup will run: none while `LYRICS_ENABLED` is false); `404 no_manual_lyrics` when the track has no manual lyrics |
| POST | `/admin/api/tracks/{id}/lyrics/requeue` | optional body `{ replace_manual?: boolean }` | `202 { queued: true }`; `404 not_found` when the track is unknown or has no title or artist; `409 lyrics_disabled` while `LYRICS_ENABLED` is false; `409 manual_lyrics` for manual lyrics unless `replace_manual` is true |
| GET | `/admin/api/lyrics/search` | `q` (2–200 characters, at least one letter or digit), `limit` (1–50, default 10) | `{ data: LyricsMatch[] }` |
| POST | `/admin/api/tracks/{id}/enrich` | – | `202 { "queued": true }` (resets to pending and queues) |
| POST | `/admin/api/enrichment/retry-failed` | – | `{ "requeued": 12 }` |
| GET | `/admin/api/artists` | `q`, `sort` (`plays`\|`name`\|`tracks`), `order`, `limit`, `offset` | `{ data: [{ artist: Artist, plays, tracks, last_played }], total }` |

Search (`q`) is case- and accent-insensitive on track, album and artist names:
`ngay roi chuyen bay` matches "Ngày rời chuyến bay", and accented queries still
match. It folds Vietnamese and most Latin accents (é, ñ, ü, đ, ø …) with the
`search_fold` SQL function (migration `00010_search_fold.sql`, no extension
needed). On `/admin/api/tracks`, `q` also matches the ISRC (case-insensitive).

`lyrics` on `/admin/api/tracks` filters by the lyrics state (`LyricsFilter`):
`missing` = no lyrics to show (never looked up, `not_found` or `error`; the
overview's `lyrics_missing` counts these), `unsynced` = found plain lyrics
with no time-synced version, `found` = any found lyrics, `instrumental`.
`lyrics_status` in `TrackRow` is `found`, `instrumental`, `not_found`, `error`,
or `pending` when the track was never looked up; `lyrics_synced` is true when
the lyrics have a time-synced version (as `has_synced` in `TrackLyrics`).

`audio` on `/admin/api/tracks` keeps the tracks with (`has`) or without
(`missing`) a recorded listen-along audio file, and works with the other
filters. `has_audio` in `TrackRow` says the same per track. Both always
describe the records in `track_audio`, whatever `audio_state` is. This route
never asks the bucket. `audio_state` says how to read `has_audio: false`:

- `off`: listen along is off or the S3 storage is not set up.
- `not_synced`: no complete sync is known. No sync has run, the sync status
  could not be read, or the last sync failed and no files are known from an
  earlier one. `false` then means "not checked", not "no file".
- `ready`: a complete sync is known, so `false` means "no file". A failed sync
  after a good one keeps the old records and stays `ready`.

`%` and `_` in `q` are literal. There is no index for this; the tables are small.
A functional trigram index would need the `pg_trgm` extension.

`q` also accepts a Spotify ID: a bare 22-character base62 ID
(`4uLU6hMCjMI75M1A2tKUQC`), a URI (`spotify:track:…`, `spotify:artist:…`,
`spotify:album:…`) or an `open.spotify.com` link (http or https, optional `www.`,
`intl-xx/` and `embed/` segments; `?si=…` and `#…` are ignored). The ID is
case-sensitive and matched exactly, as a bound parameter. The name search still
runs too, so results are the union of both.

| `q` kind | history and tracks match | artists match |
|---|---|---|
| track | that track | the artists of that track |
| artist | tracks by that artist | that artist |
| album | tracks on that album | the artists on tracks of that album |
| bare ID | any of the three above | any of the three above |

Other playlist, user or show links fall back to the name search.

### Lyrics

Lyrics come from [LRCLIB](https://lrclib.net) and are looked up in the
background (see [architecture](architecture.md#lyrics)). They are served only
here and through the admin MCP tools (`admin_track_lyrics`,
`admin_search_lyrics`). The public side gets only the lyrics of the song playing now
(`GET /api/v1/now-playing/lyrics`, see
[architecture](architecture.md#public-now-playing-lyrics)), never those of any
other track. The admin overview's now-playing card uses
`GET /tracks/{id}/lyrics?synced=true` for the current track; there is no
admin-only now-playing lyrics route. Credit LRCLIB wherever its lyrics are
shown; lyrics added by hand (`source: "manual"`) are shown as "Added by you"
in the admin and "Lyrics added by Bao" (no link) on the public page.

```ts
type LyricsStatus = 'found' | 'instrumental' | 'not_found' | 'error' | 'pending';
type TrackLyrics = {
  track_id: string;
  status: LyricsStatus;      // pending = not looked up yet (no row, or a pending queue row)
  source: string;            // "lrclib", "manual" (added by hand), "" when pending
  lrclib_id: number | null;
  plain: string | null;      // only when status is found
  synced?: string;           // LRC text ("[mm:ss.xx] line"), only with synced=true and when stored
  has_synced: boolean;
  attempts: number;          // failed lookups since the last success
  last_error: string;
  fetched_at: string | null; // last lookup; null before the first
  next_attempt_at: string | null; // next retry (not_found / error)
  waiting: boolean;          // a lookup is due soon: pending, queued, being looked up, re-queued, or a
                             // not_found / error retried within minutes (false when the fetcher is off)
  queued: boolean;           // waiting for a lookup worker (pending, re-queued, or a retry that is due)
  looking_up: boolean;       // a lookup worker holds the track now (lease)
  requested_at: string | null; // an admin re-queue that has not finished
  lookup_enabled: boolean;   // LYRICS_ENABLED; when false, queued / looking_up / waiting are false
  manual_at: string | null;  // manual lyrics: the last manual edit
  manual_by: string;         // manual lyrics: who made it (admin email, or "mcp")
  replace_manual: boolean;   // a re-queue with replace_manual waits: LRCLIB's next result replaces them
  translation: TrackTranslation | null; // only when status is found
};
// PUT /tracks/{id}/lyrics. Give synced, plain, or both; or instrumental with no text.
type ManualLyricsInput = { synced?: string; plain?: string; instrumental?: boolean };
// 400 invalid_lrc: { error: { code, message, lines: LrcLineError[] } }
type LrcLineError = { line: number; message: string }; // 1-based line; 0 = the text as a whole
// refused: Claude declined, or the API's content filter blocked the answer
// (last_error ends in "(content_filtered)"); final, not retried.
type TranslationStatus = 'not_queued' | 'pending' | 'done' | 'skipped' | 'refused' | 'error';
type TrackTranslation = {
  status: TranslationStatus; // not_queued = never queued (no backfill; queued when it plays or re-queued)
  stale: boolean;            // the lyrics changed since; it is being redone
  waiting: boolean;          // it will be worked on soon: leased, queued, re-queued, stale or a retry
                             // due within minutes, and no cap reached (poll only then);
                             // false when translation is off or never queued
  kind: 'synced' | 'plain' | null;
  source_language: string | null; // main language: ISO 639-1, or "und"
  languages: string[] | null;     // every language in the lyrics, main first;
                                  // null when translated before it was stored
  // Synced: one line per line of the parsed LRC (internal/lrc, src/lib/lrc.ts),
  // joined with "\n"; split it to line it up. Plain: the text, with the same
  // line breaks as the trimmed lyrics. An empty line is a line already in that
  // language (nothing to show under it).
  // null = the song is all in that language (a mixed song has both).
  en: string | null;
  vi: string | null;
  // The song title and album name in each language, from the same Claude call.
  // A null language stays as written (already in that language, or only a name);
  // the whole field is null when neither language has one, when there is no
  // album, and for translations made before it was stored (no backfill).
  title: TranslatedName | null;
  album: TranslatedName | null;
  model: string;             // the model that answered
  attempts: number;          // failures in a row
  last_error: string;
  translated_at: string | null;
  next_attempt_at: string | null; // retry of an error; null after giving up
};
type TranslatedName = { en: string | null; vi: string | null };
type TranslationQueue = {
  enabled: boolean; daily_cap: number; monthly_cap: number;
  model: string;        // TRANSLATE_MODEL, e.g. "claude-sonnet-5-5"
  queued: number;       // waiting, stale, or a retry that is due
  in_progress: number;  // leased by a worker now
  done: number; skipped: number; refused: number;
  error: number;        // failed, retry scheduled
  given_up: number;     // failed too often; re-queue to try again
  next_retry_at: string | null;
  calls_today: number; calls_month: number;      // Claude calls (UTC)
  tokens_month: { input: number; output: number };
};
type LyricsQueue = {         // exclusive counts: a queued or leased track counts only there
  enabled: boolean;          // LYRICS_ENABLED
  queued: number;            // waiting for a worker, requested and backlog included
  requested: number;         // of queued: re-queued by an admin
  backlog: number;           // of queued: never looked up (no row yet, or a pending row)
  in_progress: number;       // leased by a worker now
  found: number; instrumental: number;
  not_found: number;         // retry scheduled
  error: number;             // failed, retry scheduled
  next_retry_at: string | null;
  last_lookup_at: string | null;
  manual: number;            // of found and instrumental: added by hand
};
type LyricsMatch = { track: TrackView; snippet: string; phrase_match: boolean; has_synced: boolean };
```

Translations (Claude) are queued when a song plays, never for the whole
library (see [architecture](architecture.md#lyrics-translation)).
`POST /tracks/{id}/translation/requeue` puts the track first and clears a
refused, failed, given-up or done translation; it is audited
(`translation.requeued`) and reachable from MCP (`admin_requeue_translation`).

Lyrics lookups (LRCLIB) are a queue too, over the whole library: the song
playing now, the upcoming songs, re-queues, recent plays, then the rest (see
[architecture](architecture.md#lyrics)). `POST /tracks/{id}/lyrics/requeue`
puts the track first whatever its status (not looked up, `not_found`,
`error`, or `found`: stale lyrics are fetched again; stored lyrics stay
served until then). A track a worker holds keeps its lease and is looked up
again afterwards. When the new lyrics differ from the stored ones and the
track has a translation, that translation goes to the front of the
translation queue (it uses Claude credit); unchanged lyrics are not
translated again, and a track that was never translated gets no
translation row. It is audited (`lyrics.requeued`) and reachable from MCP
(`admin_requeue_lyrics`); `GET /lyrics/queue` is `admin_lyrics_queue`.
Manual lyrics are kept: the re-queue answers `409 manual_lyrics` unless the
body sets `replace_manual: true`, and then the next LRCLIB result replaces
them (a lookup that finds nothing keeps them).
These two re-queues and the manual lyrics routes below are the only write
routes the MCP server can reach.

#### Manual lyrics

`PUT /tracks/{id}/lyrics` stores lyrics added by hand (`source: "manual"`); a body with anything after its JSON object is `400 invalid_body`.
They win over LRCLIB: no automatic lookup (backfill, retries, the song
playing now, upcoming songs) claims or replaces them. Rules:

- The texts are normalized (byte order marks and NUL bytes removed, line
  breaks made `\n`, trailing spaces cut, blank edges dropped) and capped at
  200 000 bytes each (`400 too_large`); the body is at most 1 MiB.
- Give `synced`, `plain`, both, or `instrumental: true` with no text
  (`400 invalid_lyrics` otherwise, also for text that holds no words, such
  as only "♪"). With only `synced`, the plain text is derived: timestamps
  and metadata removed, word-less lines made stanza breaks.
- `synced` is checked line by line (`internal/lrc.Validate`, mirrored by
  `validateLrc` in `src/lib/lrc.ts`): every non-blank line is a metadata tag
  or starts with valid time tags (seconds below 60, minutes at most 999);
  lines with one time tag are in time order; no line starts more than 5 s
  after the track's end (after `[offset:]`); at least one and at most 2000
  timed lines. Errors are `400 invalid_lrc` with
  `lines: [{ line, message }]` (at most 50).
- Changed lyrics (a new source hash) put an existing translation first in
  the translation queue; saving the same lyrics again changes nothing. Text that
  differs from the stored text only by normalization is stored unchanged
  (same hash). No
  translation row is created.
- A pending lookup is cleared (re-queue, retry, `replace_manual`). A worker
  holding the track keeps its lease; its result is not stored.
- Audited as `lyrics.manual_set` (`track_id`, `status`, `synced`,
  `retranslate`) when something changed. MCP: `admin_set_lyrics`.

`DELETE /tracks/{id}/lyrics/manual` removes the manual lyrics and puts an
LRCLIB lookup first in line (a track with no title or artist loses its
lyrics row). Audited as `lyrics.manual_cleared`. MCP:
`admin_clear_manual_lyrics`.

The admin overview polls the song playing now
every 10 s while its lyrics or translation are on their way; other tracks
every minute.

An unknown track is `404 not_found`; a bad `synced` value is
`400 invalid_synced`. `GET /lyrics/search` answers `400 invalid_query` or
`400 invalid_limit` for bad parameters. It searches stored lyrics (status
`found`) with web-search syntax: plain words must all appear,
`"quoted words"` is an exact phrase, `or` gives alternatives and `-word`
excludes a word. It is case- and accent-insensitive (`search_fold`), so tones
are not told apart (ma, má and mà match each other). Exact phrase matches
(`phrase_match`) come first, then by rank. `snippet` is the best matching line
and the next one, joined by ` / ` (at most 240 characters).

The public read endpoints (`/api/v1/stats/*`, `/api/v1/now-playing/stream`) can be
used by the dashboard too (same origin), e.g. for top tracks/genres charts.

## Analytics (public API traffic)

`GET /admin/api/analytics?range=24h|7d|30d` (default `24h`). Admin, health and
metrics routes are excluded from analytics.

```json
{
  "range": "24h",
  "bucket": "hour",
  "totals": { "requests": 0, "errors": 0, "error_rate": 0.0, "p50_ms": 0, "p95_ms": 0, "p99_ms": 0, "unique_clients": 0 },
  "timeseries": [ { "bucket": "2026-11-05T17:00:00Z", "requests": 0, "errors": 0, "p95_ms": 0 } ],
  "routes": [ { "route": "/api/v1/now-playing", "method": "GET", "requests": 0, "errors": 0, "p50_ms": 0, "p95_ms": 0, "avg_ms": 0 } ],
  "status_codes": [ { "code": 200, "count": 0 } ],
  "top_origins": [ { "origin": "https://example.com", "count": 0 } ]
}
```
`errors` = status ≥ 500. Buckets are hourly (`24h`, `7d`) or daily (`30d`);
empty buckets are included with zeros. `timeseries` is ordered oldest first.

## Analytics (public page visitors)

`GET /admin/api/analytics/pages?range=24h|7d|30d&tz=<IANA>` (same ranges and
time-zone handling as the API analytics):

```json
{
  "range": "24h", "bucket": "hour", "time_zone": "UTC",
  "totals": { "views": 0, "visitors": 0, "avg_visible_ms": 0, "live_now": 0 },
  "timeseries": [ { "bucket": "2026-11-05T17:00:00Z", "views": 0 } ],
  "paths": [ { "name": "/", "views": 0 } ],
  "referrers": [ { "name": "google.com", "views": 0 } ],
  "devices": [ { "name": "mobile", "views": 0 } ],
  "browsers": [ { "name": "Safari", "views": 0 } ],
  "countries": [ { "name": "CA", "views": 0 } ]
}
```

- **Collection**: the public page sends `POST /api/v1/events` beacons, one
  `{"type":"pageview","path","referrer","width"}` per page view and
  `{"type":"engagement","path","width","visible_ms"}` when the page is hidden.
  The endpoint always answers `202` for a valid event, or `400`/`413` otherwise.
- **Privacy**: no cookies, no client storage, no IDs; IPs are never stored.
  `visitors` comes from a salted hash of IP + user agent that changes every UTC
  day, kept in a Redis HyperLogLog for 40 days. `live_now` counts visitors seen
  in the last 5 minutes. Rows keep only coarse dimensions: device class from
  the viewport width, browser family, Cloudflare's country code, and the
  referring host (empty = direct, including visits from the site itself).
- **Exclusions**: automated browsers (`navigator.webdriver`, which covers the
  e2e tests) don't send beacons; bots, crawlers, monitors and headless
  browsers matched by user agent are accepted but not counted.
- `avg_visible_ms` = total visible time ÷ views; each report is capped at 30
  minutes. Data is pruned after 90 days, like the API analytics.

## Audit log

`GET /admin/api/audit?limit&cursor` → `{ data: [{ id, at, actor, action, detail, ip }], next_cursor }`.
`actor` is the admin's email (or `system`). Actions: `auth.forbidden`, `spotify.authorized`,
`spotify.authorize_failed`, `settings.email.updated`, `settings.email.tested`,
`enrichment.requeued`, `playlist.refreshed`, `top_playlists.run`,
`top_playlists.generated`, `top_playlists.regenerated`, `top_playlists.hidden`,
`top_playlists.shown`, `backups.run_requested`, `backups.refresh_requested`,
`backups.settings_updated`, `backups.settings_reset` (detail: `{ field: { from, to } }` for each change),
`listener.invited`, `listener.resent`, `listener.revoked`, `listener.accepted` (see [Listeners](#listeners)),
`listen.audio_synced` (see [Audio files](#audio-files)), `listener.requested`, `listener.request_invited`,
`listener.request_dismissed`, `listener.regranted`, `listener.link_created`, `listener.link_cancelled`,
`listener.link_claimed`, `listener.unused_account_deleting`, `listener.unused_account_deleted`, `settings.invite_email.updated`, `settings.invite_email.reset`,
`settings.invite_email.tested`.

## Playlists

Plays record their Spotify *context* (`listening_history.context_type/context_id`).
Playlist metadata is fetched from Spotify when a playlist is first played from
(refreshed after 24 h). Spotify-generated mixes and playlists the app can't
read are stored with `available: false` (no name/cover).

```ts
type Playlist = {
  id: string; available: boolean; name?: string; description?: string;
  owner_id?: string; owner_name?: string; cover_image_url?: string;
  external_url?: string; uri?: string; public: boolean | null;
  collaborative: boolean; tracks_total: number | null; fetched_at: string
}
type RecentPlaylist = { playlist: Playlist; plays: number; last_played: string }
```

| Method | Path | Query | Response |
|---|---|---|---|
| GET | `/admin/api/playlists` | `limit` (1–100), `offset` | `{ data: RecentPlaylist[], total }` — every playlist ever played from, newest first, incl. private/unavailable |
| POST | `/admin/api/playlists/{id}/refresh` | – | `Playlist` (re-fetched from Spotify); `503 spotify_error` when Spotify fails |

Public (no auth): `GET /api/v1/playlists/recent?limit=5` → `{ data: RecentPlaylist[] }`
— only public playlists (unless `PUBLIC_SHOW_PRIVATE_PLAYLISTS=true`), cached.

## Top 50 playlists

The API generates a public Spotify playlist of the 50 most-played tracks of
every completed week (ISO, Monday–Sunday), month and year
(`TOP_PLAYLISTS_PERIODS`, boundaries in `TOP_PLAYLISTS_TIME_ZONE`). Each
period has one row whose `status` is its state: `pending` → `created` |
`empty`, with `waiting_auth` (Spotify not connected or missing
`playlist-modify-public`; re-authorize in Settings → Spotify) and `failed`
(retried with backoff, see `next_attempt_at`). A generator tick runs every
`interval_seconds` and handles the most recently completed period of every
enabled kind; the endpoints below run it on demand, backfill older periods and
regenerate existing ones.

**Live playlists.** Kinds in `TOP_PLAYLISTS_LIVE` (default `week`; `none`
disables) also get a playlist of the **current, unfinished** period: it is
created (`created`, `live: true`) on the period's first plays, ranking
`[period_start, now)`, and re-ranked by the same tick every
`live_refresh_seconds` (`TOP_PLAYLISTS_LIVE_REFRESH`, default 1 h, min 10 min).
An unchanged order only updates the stored plays; a new order replaces the
items of the same playlist. `refreshed_at` moves only on a successful refresh;
a failed refresh keeps the row published and live, sets `last_error` and
`next_attempt_at` (one interval later; `attempts` stays 0). The Spotify
description says how often it is updated ("updated hourly", "every 2 hours",
…). Once the period has ended for `FinalizeGrace` (15 min, so late plays still
count) a tick **finalizes it in place**: full-period ranking, items replaced if
needed, the Spotify description changed to the final one, and `live: false`
(`published_at` kept). Every ended live row is finalized, oldest first and a
few per tick, also ones a long outage left behind. A failed finalization keeps
the row live, sets `last_error` and retries with backoff (`attempts` /
`next_attempt_at`). A final publish whose description update failed is
published anyway and finalized the same way later. The live and final playlist
are the same Spotify playlist with the same name.

`live` in responses (admin and public) is `true` only while the period is
running: a row whose period ended but is not finalized yet is reported as
finished (`live: false`).

**Keeping the newest.** Only the newest `keep` (`TOP_PLAYLISTS_KEEP`, default
3; `0` keeps all) `created` playlists per kind are kept; the live one and
hidden ones count. A tick prunes older ones: the row becomes `pruned`
(`pruned_at`), leaves the public page and the Spotify playlist is deleted
(retried on later ticks until Spotify confirms; `last_error` shows a failure).
A `failed` or `waiting_auth` row that holds a Spotify playlist is pruned the
same way once `keep` newer `created` playlists of its kind exist.
Pruned rows are history: they cannot be regenerated, hidden or shown.

**Restoring deleted playlists.** Every `verify_seconds`
(`TOP_PLAYLISTS_VERIFY`, default 1 h; `0` = off) the kept playlists are
checked against the Spotify account's library (`verified_at`). A playlist
deleted in the Spotify app is followed again with its stored tracks, or
recreated under a new `spotify_id` when Spotify no longer has it;
`restored_at` is set and the row stays `created`. A failed restore only sets
`last_error` and is retried by the next check.

**Names.** Playlists are named `{owner}'s Top 50 · {label}`. `owner` is
`TOP_PLAYLISTS_OWNER` (`owner_source: 'config'`), else the connected account's
display name (`'spotify'`, read by the generator and cached for a day), else
none (`''`, `'none'`: new playlists are named `Top 50 · {label}` and existing
ones keep their name). A tick renames playlists whose name differs.

```ts
type AdminTopPlaylist = {
  period: 'week' | 'month' | 'year';
  period_start: string;        // RFC 3339 in the row's zone, e.g. "2026-11-02T00:00:00-05:00"
  period_end: string;          // exclusive
  time_zone: string;           // zone the period was generated in
  label: string;               // "Week of Nov 2, 2026", "November 2026", "2026"
  name: string;                // Spotify playlist name
  status: 'pending' | 'created' | 'empty' | 'waiting_auth' | 'failed' | 'pruned';
  hidden: boolean;             // left out of the public page
  spotify_id: string | null;
  spotify_url: string | null;
  track_count: number;
  total_plays: number;
  attempts: number;            // failed attempts since the last success
  last_error: string | null;
  next_attempt_at: string | null;  // UTC; earliest automatic retry
  published_at: string | null;     // UTC; last successful publish (a live row keeps its first publish)
  live: boolean;                   // live playlist of a period that is still running
  refreshed_at: string | null;     // UTC; last successful live refresh or the finalization (null for rows never refreshed)
  pruned_at: string | null;        // UTC; when the row was pruned (status 'pruned')
  restored_at: string | null;      // UTC; last restore after the playlist was deleted outside this system
  verified_at: string | null;      // UTC; last check against the Spotify library
  created_at: string;
  updated_at: string;
};
type TopPlaylistTrack = { position: number; plays: number; track: TrackView };  // as in /api/v1/playlists/top
type TopPlaylistsStatus = {
  enabled: boolean;
  periods: ('week' | 'month' | 'year')[];  // enabled kinds, [] when disabled
  time_zone: string;                       // configured zone ("UTC" when disabled)
  authorized: boolean;                     // Spotify connected and playlist-modify-public granted (unknown scopes count as granted)
  interval_seconds: number;                // 600
  live_periods: ('week' | 'month' | 'year')[];  // kinds with a live playlist ([] when none or disabled)
  live_refresh_seconds: number;            // live refresh interval, 3600 by default
  keep: number;                            // playlists kept per kind; 0 = all
  verify_seconds: number;                  // time between two Spotify checks; 0 = off
  owner: string;                           // owner in playlist names; '' when none
  owner_source: 'config' | 'spotify' | 'none';
};
```

`{period}` is `week`, `month` or `year`; `{start}` is a row's `period_start`
exactly as returned, URL-encoded (`encodeURIComponent`). Any RFC 3339 form of
the same instant is accepted.

| Method | Path | Body / query | Response |
|---|---|---|---|
| GET | `/admin/api/top-playlists` | `period` (optional), `limit` (1–100, default 50), `offset` | `{ data: AdminTopPlaylist[], total, status: TopPlaylistsStatus }` — every row of every status, newest period first |
| GET | `/admin/api/top-playlists/{period}/{start}` | – | `{ data: AdminTopPlaylist & { tracks: TopPlaylistTrack[] } }` — with the stored snapshot (`[]` when none) |
| POST | `/admin/api/top-playlists/run` | – | `{ data, total, status }` (first page, after the run) — runs one generator tick now |
| POST | `/admin/api/top-playlists/verify` | – | `{ data, total, status }` (first page, after the check) — checks the playlists against Spotify now and restores deleted ones (ignores `verify_seconds`) |
| POST | `/admin/api/top-playlists/generate` | `{ "period": "month", "date": "2026-07-15" }` | `{ data: AdminTopPlaylist }` — generates (or refreshes) the completed period containing `date` (a calendar date in the configured zone) |
| POST | `/admin/api/top-playlists/{period}/{start}/regenerate` | – | `{ data: AdminTopPlaylist }` — regenerate / retry an existing row; on a live row of the running period: refresh now (ignores the interval); on a live row whose period ended: finalize now (ignores the backoff and the 15 min grace) |
| PATCH | `/admin/api/top-playlists/{period}/{start}` | `{ "hidden": true }` | `{ data: AdminTopPlaylist }` — hide or show it on the public page |

Generate and regenerate are forced: they ignore the created / empty / backoff
rules of the tick, re-rank the period, and then create the Spotify playlist if
the row has none, or replace the items of the **same** playlist (never a
duplicate). An `empty` period whose plays were imported later becomes
`created`. Mutation responses reflect the stored row; failures of rows that are
not yet published are stored exactly like the tick stores them (`failed` /
`waiting_auth`). Store writes complete even if the request times out.

**Regenerating never unpublishes.** For a `created` row:
- Spotify authorization is checked first; if it is missing nothing is written
  (`412`) and the row stays `created`.
- If the period now ranks no tracks, nothing changes (`409 no_plays`).
- On any Spotify or store failure the row stays `created` with its
  `published_at`, `attempts` and `next_attempt_at`; only `last_error` is set
  (`503`, or `412` for a Spotify permission error).
- The stored snapshot is replaced only after Spotify accepted the new items,
  so it always matches the playlist. A success clears `last_error`.

Hiding drops the public response cache; the playlist stays in the Spotify
account. There is no delete (pruning removes old playlists automatically).

Errors: `400 invalid_period | invalid_start | invalid_date | invalid_body |
invalid_limit | invalid_offset` (`date` must be a `YYYY-MM-DD` date from
2000-01-01 on), `400 period_not_completed` (the period is still running or in
the future; for regenerate only when the kind has no live playlist), `400 invalid_period` also when the kind is not in
`TOP_PLAYLISTS_PERIODS`, `400 period_too_old` (generate of a period older
than the newest `keep` of its kind; message "only the newest N playlists per
kind are kept"), `404 not_found`, `409 pruned` (regenerate, generate or PATCH
hidden of a pruned row), `409 busy` (another generation holds
the lock; retry shortly), `409 no_plays` (regenerating a published playlist
whose period has no plays; message "no plays in this period; playlist left
unchanged"), `412 spotify_not_authorized` (Spotify not connected or missing
`playlist-modify-public`; a not-yet-published row is now `waiting_auth` and
`message` is its `last_error`), `503 spotify_error` (the row is now `failed`,
or a published row kept with `last_error`; `message` includes the
`last_error`), `503 top_playlists_disabled` for every mutation — run,
verify, generate, regenerate **and PATCH hidden** — while the feature is disabled (the
list and detail still answer, with `status.enabled: false`). Run, verify, generate and
regenerate are bounded to 25 s.

Audit actions: `top_playlists.run`, `top_playlists.verified`, `top_playlists.generated`,
`top_playlists.regenerated`, `top_playlists.hidden`, `top_playlists.shown`
(detail: `period`, `period_start`, `status`, `spotify_id`; `run`: `periods`).

## Backups

Off-site backups run in a separate container (`deploy/backup`, see
[backup.md](backup.md)). The API holds no storage credentials: the two talk
only through the database. The container writes its heartbeat
(`backup_agent`, every minute), its runs (`backup_runs`) and a snapshot of the
stored backups (`backup_inventory`); the API queues requests
(`backup_requests`) that the container claims within a minute. Nothing here
contains secrets: the destination is redacted (`s3:<bucket>/<prefix>` or
`remote:<scheme>/<prefix>`) and recipients are age **public** keys.

```ts
type BackupRun = {
  id: number; trigger: "schedule" | "manual" | "start" | "retry"
  status: "running" | "success" | "failed"
  started_at: string; finished_at: string | null
  name: string | null; size_bytes: number | null; sha256: string | null; tables: number | null
  error: string | null          // short, secrets-free
  requested_by: string | null   // admin email for dashboard runs
  duration_ms: number | null    // null while running
}
type BackupObject = { name: string; size_bytes: number; created_at: string }
type BackupAgent = {
  last_seen_at: string; version: string | null
  configured: boolean           // destination + recipient set
  config_error: string | null   // why a partial config is refused
  destination: string | null; recipients: string[]
  backup_time: string           // effective HH:MM UTC
  keep_days: number; keep_min: number; paused: boolean   // always set by the agent
  next_run_at: string | null
  settings_source: "env" | "admin"
}
type BackupSettings = { time: string; keep_days: number; keep_min: number; paused: boolean
                        source: "admin" | "default" }
type BackupHealth = "ok" | "stale" | "failing" | "unconfigured" | "offline" | "paused" | "unknown"
```

| Method | Path | Body | Response |
|---|---|---|---|
| GET | `/admin/api/backups` | – | `{ data: { agent: BackupAgent \| null, last_success: BackupRun \| null, last_failure: BackupRun \| null, runs: BackupRun[] /* latest 20, newest first */, inventory: BackupObject[] /* newest first */, pending_request: { id, kind: "backup" \| "refresh", requested_at, claimed_at } \| null, settings: BackupSettings, health: BackupHealth, health_detail: string } }` |
| POST | `/admin/api/backups/run` | – | `202 { data: { id } }`; `409 already_pending` while a backup request is queued or running; `503 backup_unavailable` when health is `unknown`, `offline` or `unconfigured` |
| POST | `/admin/api/backups/refresh` | – | same, for a re-list of the stored backups |
| PUT | `/admin/api/backups/settings` | `{ time: "HH:MM", keep_days, keep_min, paused }` (all required) | `{ data: BackupSettings, note }`; `422 validation_failed` with `fields` keyed `time`, `keep_days`, `keep_min`, `paused` |
| DELETE | `/admin/api/backups/settings` | – | `{ data: BackupSettings, note }` — removes the saved settings; the service goes back to its environment and built-in defaults |

- `health` (first match wins):
  - `unknown` — no heartbeat row (the backup service never ran);
  - `offline` — no heartbeat for 5 minutes;
  - `unconfigured` — the destination or recipient is missing;
  - `paused`;
  - `failing` — the newest failed run started after the newest success. A
    run still `running` after 2 h counts as failed (interrupted). Runs are
    compared by `started_at`, so a stale row marked failed later never looks
    newer than a later success;
  - `stale` — the scheduled run (`next_run_at`) is more than 1 h 30 min
    late (retry delay + 1 h) and no run started since (detail "scheduled
    backup did not run"); or the last success is older than 26 h (the
    `BACKUP_MAX_AGE_HOURS` default); or none succeeded and the first run is
    older than 26 h;
  - else `ok`.
- `health_detail` is a one-line, human explanation of `health`, e.g.
  "backup service not running", "the last backup failed at 2026-11-09
  03:01 UTC" or "scheduled backup did not run". Show it next to the chip.
- `pending_request` is the oldest unfinished request (backups first).
  Requests claimed (or, if unclaimed, made) more than 2 h ago are ignored
  and no longer block new ones. A `running` run never blocks a request by
  itself.
- Settings are stored as plain JSON in `settings` key `backup`. `time` is
  UTC; `keep_days` 0–3650 (0 keeps all); `keep_min` 1–1000. `source` is
  `default` until they are saved (and again after DELETE); then the values
  are the agent's effective ones (its environment), else the built-in
  defaults (03:00, 30, 7). Right after a DELETE, while the agent still
  reports dashboard values, the built-in defaults are shown. The agent
  applies changes within a minute. Paused stops scheduled runs only; "Back
  up now" still works.
- Alerts (same hourly check as the Spotify expiry alerts): an email when
  health is `failing` or `stale` (at most once a day per state), and once per
  outage when the service has been offline for more than an hour. A failure
  is alerted only once its automatic retry had a chance: when the failed run
  was itself a `retry`, or it is at least 45 min old. No alert when backups
  were never set up (`unknown`, `unconfigured`) or are paused. The button
  links to `/admin/settings/backups`.

## Time handling

- All timestamps in requests and responses are RFC 3339 **UTC** instants;
  the server stores `timestamptz` and computes in UTC.
- `GET /admin/api/analytics` accepts `tz` (IANA name, e.g. `Asia/Ho_Chi_Minh`;
  default UTC). Daily buckets (`30d`) are calendar days in that zone,
  DST-safe; the response echoes `time_zone`. Hourly buckets are UTC hours.
  Unique-client counts are per UTC day.
- Clients must format with `Intl.DateTimeFormat` using the browser's zone
  (`Intl.DateTimeFormat().resolvedOptions().timeZone`) and never hand-roll UTC
  offsets. Date-only strings such as album `release_date` ("2020",
  "2020-05", "2020-05-01") are calendar values, not instants — never parse
  them with `new Date()`.

### Stale browser time-zone data

Browsers bundle their own copy of the IANA database (ICU), which can lag
real-world rule changes (e.g. a region abolishing or adopting DST).
`GET /api/v1/timezone?tz=<IANA>` (public, cached 5 min) returns the server's
current view: `{ tz, abbreviation, offset_minutes, offset: "-06:00", now, source }`.
Clients compare it with `Intl` for the same zone; if they disagree, they format
with `timeZone: offset` (fixed-offset `Intl` zone) and label it `GMT-6`. A user
override (Appearance → Time zone) covers browsers that can't report a zone.
