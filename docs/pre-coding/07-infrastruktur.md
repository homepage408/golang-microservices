# 07 — Infrastruktur dan Konfigurasi

## 1. Lingkungan lokal

`docker-compose.yml` hanya menjalankan dependensi. Service Go dijalankan lewat `make run-*`.

| Container | Image | Healthcheck |
| :--- | :--- | :--- |
| `postgres` | `postgres:18.7-alpine` | `pg_isready` |
| `redis` | `redis:8.12.2-alpine` | `redis-cli ping` |
| `kafka` | `apache/kafka:4.3.2` | `kafka-broker-api-versions.sh` |
| `mailpit` | `axllent/mailpit:v1.35.1` | `/mailpit readyz` |

- Semua port diikat ke `127.0.0.1`, bukan `0.0.0.0`.
- Port host sengaja tidak memakai nomor bawaan, supaya tidak bentrok dengan project lain: PostgreSQL 15432, Redis 16379, Kafka 19092, Mailpit 18025 dan 11025. Semuanya bisa diganti di `.env`.
- PostgreSQL dan Redis hanya dinyalakan jika `COMPOSE_PROFILES=bundled`. Tanpa itu, service memakai server yang sudah ada, dan `make db-setup` membuat database serta role project ini di sana. Jika limit koneksinya 100, pakai `DB_MAX_CONNS=5`.
- Topik dibuat oleh `tools/topics`, yang aman dijalankan berulang.
- `make env` membuat `.env` dengan password acak. `scripts/with-env.sh` meneruskan hanya kredensial database milik service yang dijalankan.
- Volume PostgreSQL 18 dipasang di `/var/lib/postgresql`, bukan `/var/lib/postgresql/data` seperti versi 17 ke bawah.
- Script init membuat keenam database dan role masing-masing.
- PostgreSQL dijalankan dengan `max_connections=300`.
- Kafka butuh dua listener: satu untuk host, satu untuk antar-container.

## 2. PostgreSQL pool

Koneksi maksimal per instance harus dihitung dari **semua** service yang berbagi server, bukan satu service saja.

```text
MaxConns = (max_connections - cadangan) / total instance, termasuk instance tambahan saat deploy
         = (300 - 20) / (6 service × (3 + 1))
         = 280 / 24 ≈ 11, dibulatkan ke 10
```

> **Perubahan dari PRD v1.1.** Dengan enam service, limit bawaan 100 hanya menyisakan 3 koneksi per instance. Karena itu `max_connections` dinaikkan ke 300. Jika server produksi tidak mengizinkannya, kurangi replika atau pakai PgBouncer.

| Variabel | `pgxpool` | Dev | Prod |
| :--- | :--- | :---: | :---: |
| `DB_MAX_CONNS` | `MaxConns` | 10 | **10** |
| `DB_MIN_CONNS` | `MinConns` | 1 | **2** |
| `DB_CONN_MAX_LIFETIME` | `MaxConnLifetime` | 30m | 30m |
| `DB_CONN_MAX_LIFETIME_JITTER` | `MaxConnLifetimeJitter` | 5m | 5m |
| `DB_CONN_MAX_IDLE_TIME` | `MaxConnIdleTime` | 5m | 5m |
| `DB_HEALTH_CHECK_PERIOD` | `HealthCheckPeriod` | 1m | 1m |

- `DB_MAX_IDLE_CONNS` dihapus, karena itu parameter `database/sql` dan tidak ada padanannya di `pgxpool`.
- Jitter mencegah semua koneksi diperbarui bersamaan.
- `MinConns` produksi diturunkan dari 5 ke 2, supaya 24 instance tidak menahan 120 koneksi menganggur.
- PgBouncer dipertimbangkan saat hasil rumus turun di bawah 5 dan `max_connections` tidak bisa dinaikkan.
- booking-service boleh mendapat jatah lebih besar dari service lain setelah ada hasil uji beban.

## 3. Redis

| Parameter | Nilai |
| :--- | :--- |
| `PoolSize` / `MinIdleConns` | 10 / 3 |
| `DialTimeout` / `ReadTimeout` / `WriteTimeout` | 5s / 3s / 3s |

Untuk rate limit dan cache, context per operasi dibatasi 200 ms, supaya Redis yang lambat tidak menahan request sampai 3 detik.

| Key | Pemilik | TTL |
| :--- | :--- | :--- |
| `rl:{route}:{jenis}:{ip, hash email, atau user_id}` | gateway | Sesuai jendela limit |
| `event:detail:v1:{event_id}` | event-service | 5 menit ± jitter, hanya event yang sudah dipublikasikan |
| `user:profile:v1:{user_id}` | user-service | 5 menit ± jitter |

## 4. Kafka

| Bagian | Pengaturan |
| :--- | :--- |
| Topik | 7 topik di [05](05-api-contract.md#31-daftar-topik), masing-masing 3 partisi; satu topik retry dan satu DLQ per consumer group, masing-masing 1 partisi |
| Replikasi | 1 di lokal; 3 dengan `min.insync.replicas=2` di produksi |
| Retensi | 7 hari, DLQ 14 hari |
| Pembuatan topik otomatis | Dimatikan |
| Producer | Sinkron, `acks=all`, idempoten, kompresi Snappy |
| Consumer | Consumer group, commit manual setelah sukses, mulai dari offset terlama |

Usecase tidak mengenal Kafka: event ditulis repository ke outbox, dan consumer ada di lapisan delivery. Jadi Kafka bisa diganti tanpa mengubah logika bisnis.

## 5. Environment variable

🔒 = rahasia, tidak boleh punya nilai default.

**Semua service:** `ENV` (`local`/`staging`/`production`, wajib diisi), `LOG_LEVEL`, `SHUTDOWN_TIMEOUT`

**Enkripsi koneksi:** `DB_SSLMODE` (default `verify-full`), `REDIS_TLS`, dan `KAFKA_TLS` (default `true`). Di luar `ENV=local`, service menolak start jika salah satunya dimatikan.

| Gateway | Keterangan |
| :--- | :--- |
| `HTTP_ADDR` | Default `:8080`; di `.env` lokal memakai `127.0.0.1:18080` |
| `AUTH_GRPC_ADDR`, `USER_GRPC_ADDR`, `EVENT_GRPC_ADDR`, `BOOKING_GRPC_ADDR`, `PAYMENT_GRPC_ADDR` | Alamat service tujuan |
| `JWT_ISSUER`, `JWT_AUDIENCE` | Harus sama dengan auth-service |
| `JWT_KEY_ID`, `JWT_PUBLIC_KEY_BASE64` | Kunci aktif |
| `JWT_PREVIOUS_KEY_ID`, `JWT_PREVIOUS_PUBLIC_KEY_BASE64` | Opsional, saat rotasi kunci |
| `CORS_ALLOWED_ORIGINS` | Daftar origin, tanpa wildcard |
| `TRUSTED_PROXIES` | Default kosong |
| `COOKIE_SECURE`, `COOKIE_SAMESITE`, `COOKIE_DOMAIN` | Default `true`, `Lax`, kosong |
| `REDIS_ADDR`, `REDIS_PASSWORD` 🔒 | |

| auth-service | Keterangan |
| :--- | :--- |
| `GRPC_ADDR` | Default `:50051` |
| `DB_HOST`, `DB_PORT`, `DB_NAME`, `DB_USER`, `DB_SSLMODE`, `DB_PASSWORD` 🔒 | Ditambah variabel pool di atas |
| `JWT_ISSUER`, `JWT_AUDIENCE`, `JWT_KEY_ID`, `JWT_PRIVATE_KEY_BASE64` 🔒 | |
| `ACCESS_TOKEN_TTL` | Default `15m` |
| `REFRESH_TOKEN_TTL`, `REFRESH_FAMILY_TTL` | Default `168h`, `720h` |
| `ARGON2_MAX_CONCURRENCY` | Default `8` |
| `KAFKA_BROKERS`, `KAFKA_USERNAME`, `KAFKA_PASSWORD` 🔒 | Kredensial wajib di luar lokal |

| event-service | Keterangan |
| :--- | :--- |
| `GRPC_ADDR` | Default `:50053` |
| `EVENT_CACHE_TTL` | Default `5m` |
| `DB_*`, `REDIS_*`, `KAFKA_*` | Sama seperti service lain |

| booking-service | Keterangan |
| :--- | :--- |
| `GRPC_ADDR` | Default `:50054` |
| `BOOKING_HOLD_TTL` | Default `10m` |
| `BOOKING_EXPIRY_INTERVAL` | Default `10s` |
| `DB_*`, `KAFKA_*` | Sama seperti service lain |

| payment-service | Keterangan |
| :--- | :--- |
| `GRPC_ADDR` | Default `:50055` |
| `BOOKING_GRPC_ADDR` | Untuk `GetPayableBooking` |
| `PAYMENT_PROVIDER` | `fake`; ditolak saat `ENV=production` |
| `PAYMENT_BASE_URL`, `PAYMENT_CHECKOUT_HOSTS` | Alamat API dan allowlist domain checkout |
| `PAYMENT_API_KEY` 🔒, `PAYMENT_WEBHOOK_SECRET` 🔒 | Minimal 32 karakter. `make run-*` hanya memberikannya ke payment-service dan fakepay |
| `PAYMENT_RECONCILE_INTERVAL` | Default `1m` |
| `DB_*`, `KAFKA_*` | Sama seperti service lain |

| fakepay | Keterangan |
| :--- | :--- |
| `FAKEPAY_ADDR` | Default `127.0.0.1:18090`, harus alamat loopback. Hanya berjalan dengan `ENV=local` |
| `FAKEPAY_WEBHOOK_URL` | Alamat webhook di gateway |
| `FAKEPAY_LATE_BY` | Jeda untuk pilihan "Kirim terlambat", default `30s` |
| `PAYMENT_API_KEY` 🔒, `PAYMENT_WEBHOOK_SECRET` 🔒 | Sama dengan payment-service |

| notification-service | Keterangan |
| :--- | :--- |
| `GRPC_ADDR` | Default `:50056`, hanya untuk health check |
| `USER_GRPC_ADDR` | Untuk `GetContact` |
| `SMTP_ADDR`, `SMTP_USERNAME`, `SMTP_PASSWORD` 🔒, `MAIL_FROM` | |
| `APP_BASE_URL` | Dasar tautan di email |
| `DB_*`, `KAFKA_*` | Sama seperti service lain |

| user-service | Keterangan |
| :--- | :--- |
| `GRPC_ADDR` | Default `:50052` |
| `AUTH_GRPC_ADDR` | Untuk `GetAccount` |
| `DB_*`, `REDIS_*`, `KAFKA_*` | Sama seperti di atas |
| `PROFILE_CACHE_TTL` | Default `5m` |

**mTLS semua service, wajib di luar lokal:** `TLS_CERT_FILE`, `TLS_KEY_FILE` 🔒, `TLS_CA_FILE`. Nama service ditulis di SAN sertifikat, misalnya `auth-service`.

Tanpa mTLS, `GRPC_ADDR` harus berupa alamat loopback seperti `127.0.0.1:50051`, jika tidak service menolak start. `make run-*` sudah mengaturnya.

Di lokal, jalankan `make certs` lalu isi `LOCAL_MTLS=true` di `.env` untuk mencobanya.

## 6. Perintah Makefile

| Perintah | Fungsi |
| :--- | :--- |
| `make env` | Membuat `.env` lokal, tidak pernah menimpa yang sudah ada |
| `make up` / `make down` | Menyalakan (termasuk membuat topik) atau mematikan dependensi lokal |
| `make reset` | Menghapus data lokal, dengan konfirmasi |
| `make keys` | Membuat kunci JWT lokal |
| `make certs` | Membuat sertifikat mTLS lokal di `secrets/certs` |
| `make proto` | Lint dan generate kode proto |
| `make proto-breaking` | Memeriksa perubahan proto yang merusak terhadap `master` |
| `make migrate-up` / `make migrate-down` | Migrasi; `down` hanya mundur satu langkah |
| `make run-<service>` | Menjalankan satu service, misalnya `make run-booking` |
| `make run-fakepay` | Menjalankan provider pembayaran simulasi |
| `make run-all` | Menjalankan semua service dan fakepay |
| `make grant-organizer EMAIL=...` / `make revoke-organizer EMAIL=...` | Memberi atau mencabut role organizer, setelah menampilkan akunnya dan meminta konfirmasi |
| `make dlq-list` / `make dlq-replay GROUP=...` | Melihat dan memutar ulang pesan DLQ |
| `make payment-retry-refund ID=... OPERATOR=... REASON=...` | Melanjutkan refund yang berhenti |
| `make payment-refund-review ID=... OPERATOR=... REASON=...` | Me-refund pembayaran `review_required` |
| `make seed` | Mengisi contoh event, hanya untuk lokal |
| `make test` / `make test-integration` | Unit test / test integrasi dan E2E |
| `make lint` / `make vuln` | Lint dan cek kerentanan |

## 7. Container produksi

Multi-stage build, binary statis, image akhir minimal, user non-root, dan filesystem read-only.
