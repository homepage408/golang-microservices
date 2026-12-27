CREATE TABLE ticket_inventory (
    ticket_type_id uuid        PRIMARY KEY,
    event_id       uuid        NOT NULL,
    event_title    text        NOT NULL,
    name           text        NOT NULL,
    price_amount   bigint      NOT NULL CHECK (price_amount > 0),
    currency       text        NOT NULL,
    total          integer     NOT NULL CHECK (total > 0),
    reserved       integer     NOT NULL DEFAULT 0 CHECK (reserved >= 0),
    sold           integer     NOT NULL DEFAULT 0 CHECK (sold >= 0),
    sales_start_at timestamptz NOT NULL,
    sales_end_at   timestamptz NOT NULL,
    CHECK (reserved + sold <= total)
);
CREATE INDEX ticket_inventory_event_idx ON ticket_inventory (event_id);

CREATE TABLE bookings (
    id              uuid        PRIMARY KEY DEFAULT uuidv7(),
    user_id         uuid        NOT NULL,
    event_id        uuid        NOT NULL,
    event_title     text        NOT NULL,
    status          text        NOT NULL DEFAULT 'pending_payment'
                    CHECK (status IN ('pending_payment', 'confirmed', 'expired', 'cancelled')),
    total_amount    bigint      NOT NULL CHECK (total_amount > 0),
    currency        text        NOT NULL,
    idempotency_key text        NOT NULL CHECK (char_length(idempotency_key) BETWEEN 16 AND 100),
    request_hash    bytea       NOT NULL,
    payment_id      uuid,
    expires_at      timestamptz NOT NULL,
    confirmed_at    timestamptz,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT bookings_idempotency_key UNIQUE (user_id, idempotency_key),
    CHECK ((status = 'confirmed') = (confirmed_at IS NOT NULL)),
    CHECK ((status = 'confirmed') = (payment_id IS NOT NULL))
);
CREATE UNIQUE INDEX bookings_one_pending_idx ON bookings (user_id, event_id) WHERE status = 'pending_payment';
CREATE INDEX bookings_expiry_idx ON bookings (expires_at) WHERE status = 'pending_payment';
CREATE INDEX bookings_user_idx   ON bookings (user_id, id DESC);

CREATE TABLE booking_items (
    booking_id     uuid    NOT NULL REFERENCES bookings (id),
    ticket_type_id uuid    NOT NULL REFERENCES ticket_inventory (ticket_type_id),
    quantity       integer NOT NULL CHECK (quantity BETWEEN 1 AND 4),
    unit_price     bigint  NOT NULL CHECK (unit_price > 0),
    PRIMARY KEY (booking_id, ticket_type_id)
);
CREATE INDEX booking_items_type_idx ON booking_items (ticket_type_id);

CREATE TABLE tickets (
    id             uuid        PRIMARY KEY DEFAULT uuidv7(),
    booking_id     uuid        NOT NULL REFERENCES bookings (id),
    ticket_type_id uuid        NOT NULL REFERENCES ticket_inventory (ticket_type_id),
    code           text        NOT NULL UNIQUE,
    created_at     timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX tickets_booking_idx ON tickets (booking_id);

CREATE TABLE booking_transitions (
    id          uuid        PRIMARY KEY DEFAULT uuidv7(),
    booking_id  uuid        NOT NULL REFERENCES bookings (id),
    from_status text,
    to_status   text        NOT NULL,
    actor_type  text        NOT NULL CHECK (actor_type IN ('user', 'system', 'payment', 'admin')),
    actor_id    text,
    reason      text,
    request_id  text,
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX booking_transitions_booking_idx ON booking_transitions (booking_id, id);

-- The app role can add records, but not rewrite them.
REVOKE UPDATE, DELETE ON booking_transitions FROM booking_app;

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
