CREATE TABLE payments (
    id                   uuid        PRIMARY KEY DEFAULT uuidv7(),
    booking_id           uuid        NOT NULL,
    user_id              uuid        NOT NULL,
    amount               bigint      NOT NULL CHECK (amount > 0),
    currency             text        NOT NULL,
    provider             text        NOT NULL,
    provider_ref         text,
    checkout_url         text,
    status               text        NOT NULL DEFAULT 'pending'
                         CHECK (status IN ('pending', 'succeeded', 'failed', 'expired', 'review_required', 'refund_pending', 'refunded')),
    expires_at           timestamptz NOT NULL,
    paid_at              timestamptz,
    -- What the provider really got, which is also what is refunded.
    received_amount      bigint      CHECK (received_amount > 0),
    received_currency    text,
    booking_confirmed_at timestamptz,
    refund_reason        text        CHECK (refund_reason IN ('booking_not_payable', 'duplicate_payment', 'amount_mismatch')),
    refund_attempts      integer     NOT NULL DEFAULT 0,
    -- NULL in status refund_pending means that an operator has to look at it.
    next_refund_at       timestamptz,
    refunded_at          timestamptz,
    created_at           timestamptz NOT NULL DEFAULT now(),
    updated_at           timestamptz NOT NULL DEFAULT now(),
    UNIQUE (provider, provider_ref),
    CHECK ((status IN ('succeeded', 'review_required', 'refund_pending', 'refunded')) = (paid_at IS NOT NULL)),
    CHECK ((paid_at IS NULL) = (received_amount IS NULL)),
    CHECK ((paid_at IS NULL) = (received_currency IS NULL)),
    CHECK (status <> 'succeeded' OR (received_amount = amount AND received_currency = currency)),
    CHECK ((status IN ('refund_pending', 'refunded')) = (refund_reason IS NOT NULL)),
    CHECK ((status = 'refunded') = (refunded_at IS NOT NULL)),
    CHECK (next_refund_at IS NULL OR status = 'refund_pending'),
    CHECK (booking_confirmed_at IS NULL OR status = 'succeeded')
);
CREATE UNIQUE INDEX payments_one_active_idx ON payments (booking_id) WHERE status IN ('pending', 'succeeded', 'review_required');
CREATE INDEX payments_booking_idx   ON payments (booking_id);
CREATE INDEX payments_reconcile_idx ON payments (id) WHERE status = 'pending';
CREATE INDEX payments_unsettled_idx ON payments (paid_at) WHERE status = 'succeeded' AND booking_confirmed_at IS NULL;
CREATE INDEX payments_refund_idx    ON payments (next_refund_at) WHERE status = 'refund_pending';
CREATE INDEX payments_review_idx    ON payments (paid_at) WHERE status = 'review_required';

CREATE TABLE payment_webhook_events (
    provider          text        NOT NULL,
    provider_event_id text        NOT NULL,
    payment_id        uuid        NOT NULL REFERENCES payments (id),
    event_type        text        NOT NULL,
    payload           jsonb       NOT NULL,
    received_at       timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (provider, provider_event_id)
);
CREATE INDEX payment_webhook_events_payment_idx ON payment_webhook_events (payment_id);

CREATE TABLE payment_transitions (
    id                uuid        PRIMARY KEY DEFAULT uuidv7(),
    payment_id        uuid        NOT NULL REFERENCES payments (id),
    from_status       text,
    to_status         text        NOT NULL,
    actor_type        text        NOT NULL CHECK (actor_type IN ('user', 'system', 'webhook', 'admin')),
    actor_id          text,
    provider_event_id text,
    reason            text,
    request_id        text,
    created_at        timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX payment_transitions_payment_idx ON payment_transitions (payment_id, id);

-- The app role can add records, but not rewrite them.
REVOKE UPDATE, DELETE ON payment_webhook_events, payment_transitions FROM payment_app;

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
