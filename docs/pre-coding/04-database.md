# 04 — Database

PostgreSQL 18, satu database per service. Tidak ada query atau foreign key lintas database; data service lain hanya diambil lewat gRPC atau event.

| Database | Pemilik | Tabel |
| :--- | :--- | :--- |
| `auth_db` | auth-service | `users`, `refresh_tokens`, `outbox_events` |
| `user_db` | user-service | `user_profiles` |
| `event_db` | event-service | `events`, `ticket_types`, `outbox_events` |
| `booking_db` | booking-service | `ticket_inventory`, `bookings`, `booking_items`, `tickets`, `booking_transitions`, `outbox_events` |
| `payment_db` | payment-service | `payments`, `payment_webhook_events`, `payment_transitions`, `outbox_events` |
| `notification_db` | notification-service | `notifications` |

Bagian 1–6 membahas fondasi auth dan user, bagian 7–12 membahas pemesanan tiket.

Setiap database punya dua role:

- `*_migrator`: pemilik tabel, hanya dipakai saat migrasi.
- `*_app`: dipakai service saat berjalan, hanya boleh `SELECT/INSERT/UPDATE/DELETE`.

## 1. Relasi

```mermaid
erDiagram
    users ||--o{ refresh_tokens : "memiliki"
    users {
        uuid id PK
        text email "unik, tanpa beda huruf besar/kecil"
        text password_hash
        text full_name
        text role
        text status
    }
    refresh_tokens {
        uuid id PK
        uuid user_id FK
        uuid family_id
        bytea token_hash UK
        boolean is_revoked
        uuid replaced_by
        timestamptz expires_at
        timestamptz family_expires_at
    }
    outbox_events {
        uuid id PK
        text topic
        text message_key
        jsonb payload
        timestamptz published_at
    }
    user_profiles {
        uuid user_id PK "sama dengan users.id, tanpa FK"
        text email
        text full_name
    }
```

## 2. Skema `auth_db`

`services/auth-service/migrations/000001_init.up.sql`

```sql
-- auth_db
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
```

`000001_init.down.sql`

```sql
-- auth_db down
DROP TABLE IF EXISTS outbox_events;
DROP TABLE IF EXISTS refresh_tokens;
DROP TABLE IF EXISTS users;
```

`000002_role_changes.up.sql` menambah tabel `role_changes`: siapa mengubah role siapa, dari apa menjadi apa, dan kapan. Barisnya ditulis dalam perintah SQL yang sama dengan perubahan role. Role `auth_app` tidak bisa mengubah atau menghapusnya.

Alasan desain:

- **`role_changes.user_id` tanpa foreign key**, supaya catatannya tetap ada setelah akun dihapus.
- **`uuidv7()`** bawaan PostgreSQL 18; di server lokal yang lebih lama, `deploy/postgres/init.sh` membuat fungsi penggantinya. ID terurut waktu, jadi index lebih rapi daripada UUID acak dan tidak butuh ekstensi.
- **`replaced_by` tanpa foreign key**, karena hanya jejak audit. Dengan begitu pembersihan token lama tidak terhambat urutan hapus.
- **`family_expires_at`** membatasi umur sesi total. Tanpa kolom ini, sesi yang terus di-refresh tidak akan pernah berakhir.
- **Kolom tambahan dari PRD v1.0:** `revoked_at`, `revoked_reason`, `family_expires_at`.

## 3. Skema `user_db`

`services/user-service/migrations/000001_init.up.sql`

```sql
-- user_db
CREATE TABLE user_profiles (
    user_id    uuid        PRIMARY KEY,
    email      text        NOT NULL,
    full_name  text        NOT NULL CHECK (char_length(full_name) BETWEEN 1 AND 100),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);
```

`000001_init.down.sql`

```sql
-- user_db down
DROP TABLE IF EXISTS user_profiles;
```

`user_id` sebagai primary key sekaligus membuat consumer aman menerima event ganda: `INSERT ... ON CONFLICT (user_id) DO NOTHING`.

## 4. Transaksi penting

### 4.1 Register

Satu transaksi: `INSERT users`, lalu `INSERT outbox_events`. Hash password dihitung **sebelum** transaksi dibuka agar koneksi tidak tertahan. Email ganda ditangkap dari pelanggaran unique index, bukan dari `SELECT` lebih dulu.

### 4.2 Rotasi refresh token

`$1` = hash token lama, `$2` = ID token baru, `$3` = hash token baru, `$4` = masa berlaku token (detik).

```sql
-- rotate
BEGIN;
-- a. Cari family. Nilainya tidak pernah berubah, jadi aman dibaca sebelum lock.
SELECT family_id FROM refresh_tokens WHERE token_hash = $1;

-- b. Serialkan semua operasi pada family yang sama.
SELECT pg_advisory_xact_lock(hashtextextended($family_id::text, 0));

-- c. Pakai token lama tepat satu kali.
UPDATE refresh_tokens
   SET is_revoked = true, revoked_at = now(), revoked_reason = 'rotated', replaced_by = $2
 WHERE token_hash = $1 AND NOT is_revoked AND expires_at > now()
RETURNING user_id, family_id, family_expires_at;

-- d. Baca users.status dan role. Jika disabled: revoke family, COMMIT, tolak.

-- e. Token pengganti, tidak boleh melewati batas umur family.
INSERT INTO refresh_tokens (id, user_id, family_id, token_hash, expires_at, family_expires_at)
VALUES ($2, $user_id, $family_id, $3,
        LEAST(now() + make_interval(secs => $4), $family_expires_at), $family_expires_at);
COMMIT;
```

Jika langkah **c** tidak mengubah baris apa pun, baca ulang token tersebut:

| Kondisi | Tindakan |
| :--- | :--- |
| `is_revoked = true` | *Reuse*: revoke seluruh family, **COMMIT**, baru kembalikan error |
| Sudah kedaluwarsa | Kembalikan error tanpa perubahan |

```sql
-- revoke family
UPDATE refresh_tokens
   SET is_revoked = true, revoked_at = now(), revoked_reason = 'reuse_detected'
 WHERE family_id = $family_id AND NOT is_revoked;
```

> **Dua jebakan implementasi**
>
> 1. Pola umum "return error berarti ROLLBACK" akan membatalkan pencabutan family. Usecase harus commit dulu, lalu mengembalikan error domain.
> 2. Tanpa lock di langkah b, rotasi yang berjalan bersamaan bisa menyisipkan token baru yang lolos dari pencabutan family.

### 4.3 Outbox relay

Baris diklaim dengan *lease*, sehingga tidak ada transaksi yang terbuka selama publish ke Kafka dan beberapa replika bisa berjalan bersamaan.

```sql
-- claim outbox
UPDATE outbox_events
   SET locked_until = now() + interval '30 seconds', attempts = attempts + 1
 WHERE id IN (
        SELECT id FROM outbox_events
         WHERE published_at IS NULL AND (locked_until IS NULL OR locked_until < now())
         ORDER BY created_at
         LIMIT 100
         FOR UPDATE SKIP LOCKED)
RETURNING id, topic, message_key, payload, request_id;
```

Setelah Kafka mengonfirmasi, isi `published_at`. Jika gagal, isi `last_error`; baris dicoba lagi setelah 2, 4, 8, … detik, maksimal 30. Jika relay mati, baris dicoba lagi setelah lease habis. Jaminannya *at-least-once*, jadi event ganda mungkin terjadi, dan event yang diulang bisa datang setelah event yang lebih baru dengan key yang sama.

## 5. Retensi

Setiap service membersihkan datanya sendiri, satu kali sehari:

| Data | Dihapus setelah |
| :--- | :--- |
| `refresh_tokens` | 7 hari sejak `family_expires_at` |
| `outbox_events` (semua database) | 7 hari sejak `published_at` |
| `payment_webhook_events` | 90 hari |
| `notifications` | 90 hari sejak `sent_at` |

`bookings`, `tickets`, dan `payments` tidak dihapus otomatis karena merupakan catatan transaksi.

## 6. Aturan migrasi

- `golang-migrate` lewat `tools/migrate`, file berurutan, selalu ada pasangan `up` dan `down`.
- Versi migrasi disimpan di schema `migrations`, yang tidak bisa diakses role aplikasi.
- Migrasi menyerah setelah 5 detik menunggu lock, supaya tidak menahan query lain.
- Migrasi dijalankan sebagai langkah terpisah (`make migrate-up`), bukan saat service start.
- Perubahan yang merusak memakai pola *expand → backfill → contract* di rilis terpisah.
- Index pada tabel yang sudah besar dibuat dengan `CREATE INDEX CONCURRENTLY` di file migrasi tersendiri.

## 7. Relasi data tiket

```mermaid
erDiagram
    events ||--o{ ticket_types : "punya"
    ticket_inventory ||--o{ booking_items : "dipesan lewat"
    bookings ||--|{ booking_items : "berisi"
    bookings ||--o{ tickets : "menerbitkan"
    payments ||--o{ payment_webhook_events : "menerima"
    events {
        uuid id PK
        uuid organizer_id
        text status "draft atau published"
    }
    ticket_types {
        uuid id PK
        uuid event_id FK
        bigint price_amount
        integer quota
    }
    ticket_inventory {
        uuid ticket_type_id PK "salinan dari event_db"
        integer total
        integer reserved
        integer sold
    }
    bookings {
        uuid id PK
        uuid user_id
        text status
        uuid payment_id "payments.id, tanpa FK"
        timestamptz expires_at
    }
    booking_items {
        uuid booking_id PK
        uuid ticket_type_id PK
        integer quantity
        bigint unit_price
    }
    tickets {
        uuid id PK
        uuid booking_id FK
        text code UK
    }
    payments {
        uuid id PK
        uuid booking_id
        text status
        bigint amount
    }
    payment_webhook_events {
        text provider PK
        text provider_event_id PK
        uuid payment_id
    }
```

- **Uang** disimpan sebagai `bigint` dalam satuan terkecil, tidak pernah `float`. Untuk IDR satuannya rupiah penuh.
- **`ticket_inventory` adalah salinan** dari event yang sudah dipublikasikan. booking-service menjadi satu-satunya pemilik angka stok, sehingga reservasi cukup memakai satu transaksi lokal.
- Tabel `outbox_events` di `event_db`, `booking_db`, dan `payment_db` identik dengan yang ada di `auth_db`.

## 8. Skema `event_db`

```sql
-- event_db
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
```

Setelah event dipublikasikan, harga dan kuota **dikunci**. Tanpa aturan ini, salinan di `booking_db` bisa berbeda dari aslinya. Publikasi dilakukan dalam satu transaksi: ubah status (hanya dari `draft`), lalu tulis `event.published` ke outbox.

## 9. Skema `booking_db`

```sql
-- booking_db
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
```

`bookings_one_pending_idx` mencegah satu user menahan banyak pesanan sekaligus untuk event yang sama.

## 10. Skema `payment_db`

```sql
-- payment_db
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
```

**Jejak audit.** Setiap perubahan status pesanan dan pembayaran menulis satu baris ke `booking_transitions` atau `payment_transitions`, di transaksi yang sama. Migrasi mencabut hak `UPDATE` dan `DELETE` pada kedua tabel ini dari role `*_app`, sehingga aplikasi hanya bisa menambah. Hal yang sama berlaku untuk `payment_webhook_events`.

## 11. Skema `notification_db`

```sql
-- notification_db
CREATE TABLE notifications (
    id              uuid        PRIMARY KEY DEFAULT uuidv7(),
    dedupe_key      text        NOT NULL UNIQUE,
    user_id         uuid        NOT NULL,
    type            text        NOT NULL CHECK (type IN ('booking_confirmed', 'booking_expired', 'payment_refunded')),
    payload         jsonb       NOT NULL,
    status          text        NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'sent', 'failed')),
    attempts        integer     NOT NULL DEFAULT 0,
    next_attempt_at timestamptz NOT NULL DEFAULT now(),
    last_error      text,
    sent_at         timestamptz,
    created_at      timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX notifications_pending_idx ON notifications (next_attempt_at) WHERE status = 'pending';
```

`dedupe_key` berisi jenis dan ID, misalnya `booking_confirmed:<booking_id>`, sehingga event ganda tidak membuat email ganda.

## 12. Transaksi tiket

Urutan lock selalu sama di semua transaksi: baris `bookings` dulu, lalu `ticket_inventory` terurut menurut `ticket_type_id`. Urutan yang konsisten mencegah *deadlock*.

### 12.1 Membuat pesanan

1. Baca harga dan `event_title` dari `ticket_inventory`, lalu hitung total di server.
2. `INSERT bookings`. Bentrok pada `bookings_idempotency_key` berarti request diulang: kembalikan pesanan lama jika `request_hash` sama, atau `409` jika berbeda.
   - Request ulang yang datang **bersamaan** bisa gagal lebih dulu di `bookings_one_pending_idx`. Jadi saat index itu dilanggar: rollback, cari pesanan lewat `(user_id, idempotency_key)`, dan baru balas `409 PENDING_BOOKING_EXISTS` jika tidak ditemukan.
3. Untuk setiap jenis tiket, tahan stok dengan update bersyarat berikut, lalu `INSERT booking_items`.

```sql
-- reserve
UPDATE ticket_inventory
   SET reserved = reserved + $quantity
 WHERE ticket_type_id = $ticket_type_id
   AND event_id = $event_id
   AND now() >= sales_start_at AND now() < sales_end_at
   AND total - reserved - sold >= $quantity;
```

Jika ada yang mengubah nol baris, seluruh transaksi di-rollback dan user mendapat `409 TICKETS_UNAVAILABLE`. Pengecekan stok lewat `SELECT` lalu `UPDATE` terpisah **dilarang**, karena dua request bisa membaca sisa stok yang sama.

### 12.2 Mengonfirmasi pesanan

Dipicu event `payment.succeeded`, dalam satu transaksi:

```sql
-- confirm
UPDATE bookings
   SET status = 'confirmed', payment_id = $payment_id, confirmed_at = now(), updated_at = now()
 WHERE id = $booking_id AND status = 'pending_payment'
   AND total_amount = $amount AND currency = $currency;
```

| Hasil | Tindakan |
| :--- | :--- |
| Satu baris berubah | Pindahkan `reserved` ke `sold`, terbitkan tiket, tulis `booking.confirmed` ke outbox |
| Sudah `confirmed` dengan `payment_id` yang sama | Event ganda, abaikan |
| Kondisi lain | Tulis `booking.payment_rejected` ke outbox agar dana dikembalikan |

Pesanan yang sudah lewat `expires_at` tetapi belum diproses job kedaluwarsa tetap boleh dikonfirmasi, karena stoknya memang masih ditahan.

### 12.3 Kedaluwarsa dan pembatalan

Satu pesanan per transaksi. `SKIP LOCKED` membuat beberapa replika bisa bekerja bersamaan.

```sql
-- expire
UPDATE bookings
   SET status = 'expired', updated_at = now()
 WHERE id = (
        SELECT id FROM bookings
         WHERE status = 'pending_payment' AND expires_at < now()
         ORDER BY expires_at
         LIMIT 1
         FOR UPDATE SKIP LOCKED)
RETURNING id;
```

Setelah itu `reserved` dikurangi sesuai `booking_items`, dan `booking.expired` ditulis ke outbox. Pembatalan oleh user memakai pola yang sama dengan syarat `user_id` dan `status = 'pending_payment'`.

Karena konfirmasi dan kedaluwarsa sama-sama mensyaratkan `status = 'pending_payment'`, hanya satu yang bisa menang.

### 12.4 Webhook pembayaran

Satu transaksi: lock semua baris `payments` milik pesanan itu terurut menurut `id`, lalu `INSERT payment_webhook_events ... ON CONFLICT DO NOTHING`. Urutannya tidak boleh dibalik, karena foreign key ikut me-lock baris `payments` dan dua webhook bisa saling menunggu. Jika barisnya sudah ada, balas `200` tanpa tindakan lain. Jika baru, terapkan perubahan status:

| Status sekarang | Webhook | Menjadi |
| :--- | :--- | :--- |
| `pending` | Berhasil | `succeeded` + `payment.succeeded` di outbox |
| `pending`, `failed`, `expired` | Berhasil, tetapi jumlah atau mata uang berbeda | `review_required`, tidak ada tiket, ditangani admin |
| `pending` | Gagal | `failed`, user boleh mencoba lagi |
| `failed` / `expired` | Berhasil (terlambat) | `succeeded` + event yang sama; booking-service yang memutuskan |
| `failed` / `expired` | Berhasil, tetapi ada pembayaran aktif lain | Langsung `refund_pending`, alasan `duplicate_payment` |
| Selain itu | Apa pun | Tidak berubah |

Aturan tambahan:

- `received_amount` dan `received_currency` selalu diisi dari yang benar-benar diterima, dan nilai itulah yang di-refund.
- Jika ada pembayaran aktif lain, baris itu didahulukan: pembayaran yang baru masuk langsung `refund_pending`, berapa pun jumlahnya.
- ID event yang sama dengan isi berbeda diabaikan dan dicatat sebagai error.
- `payment_id` yang tidak dikenal dijawab `404` dan dicatat.
- Urutan webhook tidak diasumsikan. Webhook "gagal" yang datang setelah "berhasil" tidak mengubah apa pun.

**Pembayaran yang belum terselesaikan.** payment-service menerima `booking.confirmed` dan mengisi `booking_confirmed_at`. Query berikut menemukan orang yang sudah membayar tetapi belum mendapat tiket atau refund:

```sql
-- check unsettled
SELECT id, booking_id
  FROM payments
 WHERE status = 'succeeded'
   AND booking_confirmed_at IS NULL
   AND paid_at < now() - interval '15 minutes';
```

Job yang sama juga melaporkan `review_required` dan refund yang berhenti (`refund_pending` tanpa `next_refund_at`), karena keduanya menunggu admin.

### 12.5 Pemeriksaan stok

Hasil query ini harus selalu kosong. Dipakai di test integrasi dan sebagai alarm berkala.

```sql
-- check inventory
SELECT i.ticket_type_id
  FROM ticket_inventory i
  LEFT JOIN booking_items bi ON bi.ticket_type_id = i.ticket_type_id
  LEFT JOIN bookings b       ON b.id = bi.booking_id
 GROUP BY i.ticket_type_id, i.reserved, i.sold
HAVING i.reserved <> COALESCE(sum(bi.quantity) FILTER (WHERE b.status = 'pending_payment'), 0)
    OR i.sold     <> COALESCE(sum(bi.quantity) FILTER (WHERE b.status = 'confirmed'), 0);
```
