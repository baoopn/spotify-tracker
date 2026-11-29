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
-- True when the row's email came from a link: until accepted, its access ends with that link
-- (unless an admin emailed an invitation since), and it never lets a revoked person in.
ALTER TABLE listeners ADD COLUMN via_link boolean NOT NULL DEFAULT false;
-- True while only links made the row (no admin invited it): when its links have all ended, a new
-- link may take its email over.
ALTER TABLE listeners ADD COLUMN link_created boolean NOT NULL DEFAULT false;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE listeners DROP COLUMN link_created;
ALTER TABLE listeners DROP COLUMN via_link;
DROP TABLE listener_links;
-- +goose StatementEnd
