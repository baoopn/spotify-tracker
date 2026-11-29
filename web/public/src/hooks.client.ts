// Runs before the app starts: an invite token must be out of the URL before
// Clerk (hash routing) or anything else reads it.
import { listenInvite } from '#lib/listen/invite.svelte.js';

listenInvite.start();
