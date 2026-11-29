-- +goose Up
-- +goose StatementBegin
-- Invite links for /listen: one person per link. Only the SHA-256 of the token is stored. A claim
-- (claimed_email) proves nothing about the email: the person is a listener only after signing in
-- with it, which sets used_at. Links are deleted 90 days after they end.
CREATE TABLE listener_links (
    id            bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    token_hash    bytea       NOT NULL UNIQUE CHECK (length(token_hash) = 32),
    label         text        CHECK (length(label) BETWEEN 1 AND 80),
    listener_id   bigint      REFERENCES listeners (id) ON DELETE CASCADE,
    claimed_email text        CHECK (claimed_email = lower(claimed_email) AND length(claimed_email) BETWEEN 3 AND 254),
    claims        integer     NOT NULL DEFAULT 0,
    created_by    text        NOT NULL,
    created_at    timestamptz NOT NULL DEFAULT now(),
    expires_at    timestamptz NOT NULL,
    used_at       timestamptz,
    cancelled_at  timestamptz,
    CHECK (claimed_email IS NULL OR listener_id IS NOT NULL),
    CHECK (used_at IS NULL OR cancelled_at IS NULL)
);
CREATE INDEX listener_links_listener_idx ON listener_links (listener_id) WHERE listener_id IS NOT NULL;
-- The email (and Clerk account, if any) an admin invited; NULL for a row only links made. While a
-- pending row's email is another one, it came from a link: its access ends with that link.
-- via_link: the email came from a link, so a revoked person is never accepted with it.
ALTER TABLE listeners ADD COLUMN via_link boolean NOT NULL DEFAULT false;
ALTER TABLE listeners ADD COLUMN invited_email text;
ALTER TABLE listeners ADD COLUMN invited_user_id text;
UPDATE listeners SET invited_email = email, invited_user_id = clerk_user_id;
-- Clerk accounts our own create call made for a claim: the only ones that may ever be deleted as
-- unused. No foreign keys: a record outlives its link and listener rows.
CREATE TABLE listener_link_accounts (
    clerk_user_id      text        PRIMARY KEY,
    link_id            bigint,
    email              text        NOT NULL CHECK (email = lower(email)),
    account_created_at timestamptz NOT NULL,
    created_at         timestamptz NOT NULL DEFAULT now(),
    candidate_since    timestamptz,
    deleted_at         timestamptz,
    kept_reason        text,
    CHECK (deleted_at IS NULL OR kept_reason IS NULL)
);
CREATE INDEX listener_link_accounts_email_idx ON listener_link_accounts (email);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE listener_link_accounts;
-- Without links nothing would limit a pending row whose email came from one.
DELETE FROM listeners WHERE status = 'invited' AND invited_email IS DISTINCT FROM email;
ALTER TABLE listeners DROP COLUMN invited_user_id;
ALTER TABLE listeners DROP COLUMN invited_email;
ALTER TABLE listeners DROP COLUMN via_link;
DROP TABLE listener_links;
-- +goose StatementEnd
