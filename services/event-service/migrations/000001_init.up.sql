CREATE TABLE events (
    id           uuid        PRIMARY KEY DEFAULT uuidv7(),
    organizer_id uuid        NOT NULL,
    title        text        NOT NULL CHECK (char_length(title) BETWEEN 3 AND 150),
    description  text        NOT NULL DEFAULT '' CHECK (char_length(description) <= 5000),
    venue        text        NOT NULL CHECK (char_length(venue) BETWEEN 1 AND 150),
    city         text        NOT NULL CHECK (char_length(city) BETWEEN 1 AND 100),
    starts_at    timestamptz NOT NULL,
    ends_at      timestamptz NOT NULL,
    status       text        NOT NULL DEFAULT 'draft' CHECK (status IN ('draft', 'published')),
    published_at timestamptz,
    search       tsvector    GENERATED ALWAYS AS (to_tsvector('simple', title || ' ' || venue || ' ' || city)) STORED,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    CHECK (ends_at > starts_at),
    CHECK ((status = 'published') = (published_at IS NOT NULL))
);
CREATE INDEX events_published_idx ON events (starts_at, id) WHERE status = 'published';
CREATE INDEX events_organizer_idx ON events (organizer_id, id DESC);
CREATE INDEX events_search_idx    ON events USING gin (search);

CREATE TABLE ticket_types (
    id             uuid        PRIMARY KEY DEFAULT uuidv7(),
    event_id       uuid        NOT NULL REFERENCES events (id) ON DELETE CASCADE,
    name           text        NOT NULL CHECK (char_length(name) BETWEEN 1 AND 50),
    price_amount   bigint      NOT NULL CHECK (price_amount > 0),
    currency       text        NOT NULL DEFAULT 'IDR' CHECK (currency = 'IDR'),
    quota          integer     NOT NULL CHECK (quota BETWEEN 1 AND 100000),
    sales_start_at timestamptz NOT NULL,
    sales_end_at   timestamptz NOT NULL,
    UNIQUE (event_id, name),
    CHECK (sales_end_at > sales_start_at)
);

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
