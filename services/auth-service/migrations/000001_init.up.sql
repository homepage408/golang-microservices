CREATE TABLE users (
    id            uuid        PRIMARY KEY DEFAULT uuidv7(),
    email         text        NOT NULL CHECK (char_length(email) BETWEEN 3 AND 254),
    password_hash text        NOT NULL,
    full_name     text        NOT NULL CHECK (char_length(full_name) BETWEEN 1 AND 100),
    role          text        NOT NULL DEFAULT 'user'   CHECK (role IN ('user', 'organizer', 'admin')),
    status        text        NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'disabled')),
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX users_email_lower_key ON users (lower(email));

CREATE TABLE refresh_tokens (
    id                uuid        PRIMARY KEY DEFAULT uuidv7(),
    user_id           uuid        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    family_id         uuid        NOT NULL,
    token_hash        bytea       NOT NULL UNIQUE CHECK (octet_length(token_hash) = 32),
    is_revoked        boolean     NOT NULL DEFAULT false,
    revoked_at        timestamptz,
    revoked_reason    text        CHECK (revoked_reason IN ('rotated', 'logout', 'reuse_detected', 'user_disabled')),
    replaced_by       uuid,
    expires_at        timestamptz NOT NULL,
    family_expires_at timestamptz NOT NULL,
    created_at        timestamptz NOT NULL DEFAULT now(),
    CHECK (expires_at <= family_expires_at),
    CHECK (is_revoked = (revoked_at IS NOT NULL)),
    CHECK (is_revoked = (revoked_reason IS NOT NULL))
);
CREATE INDEX refresh_tokens_user_id_idx        ON refresh_tokens (user_id);
CREATE INDEX refresh_tokens_family_id_idx      ON refresh_tokens (family_id);
CREATE INDEX refresh_tokens_family_expires_idx ON refresh_tokens (family_expires_at);

CREATE TABLE outbox_events (
    id           uuid        PRIMARY KEY DEFAULT uuidv7(),
    topic        text        NOT NULL,
    message_key  text        NOT NULL,
    payload      jsonb       NOT NULL,
    request_id   text,
    attempts     integer     NOT NULL DEFAULT 0,
    last_error   text,
    locked_until timestamptz,
    published_at timestamptz,
    created_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX outbox_events_pending_idx ON outbox_events (created_at) WHERE published_at IS NULL;
