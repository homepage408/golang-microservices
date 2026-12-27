# 01 — Kebutuhan Project

Versi dicek pada 24 Desember 2026 dari Go module proxy, go.dev, endoflife.date, dan Docker Hub. Pakai versi patch terbaru dari jalur yang sama saat mulai coding.

## 1. Yang dibangun

| Komponen | Jenis | Tanggung jawab |
| :--- | :--- | :--- |
| `gateway` | Service HTTP | Satu-satunya pintu masuk: routing, JWT, cookie, CORS, rate limit, REST ke gRPC |
| `auth-service` | Service gRPC | Akun, password, JWT, refresh token, outbox |
| `user-service` | Service gRPC + consumer | Profil user, contoh cache dan consumer Kafka |
| `event-service` | Service gRPC | Event, jenis tiket, pencarian, publikasi |
| `booking-service` | Service gRPC + consumer + job | Stok, pesanan, tiket, kedaluwarsa |
| `payment-service` | Service gRPC + consumer + job | Tagihan, webhook, refund, rekonsiliasi |
| `notification-service` | Consumer + worker | Email dari event Kafka, tanpa API |
| `tools/fakepay` | Tool lokal | Provider pembayaran simulasi: halaman bayar dan webhook bertanda tangan |
| `proto/`, `gen/` | Kontrak | File `.proto` dan kode hasil generate |
| `pkg/` | Library bersama | Logger, error, config, JWT, interceptor |

`fakepay` sengaja dibuat sebagai program terpisah, supaya jalur webhook yang diuji sama dengan jalur provider asli.

## 2. Runtime dan infrastruktur

| Kebutuhan | Versi | Catatan |
| :--- | :--- | :--- |
| Go | **1.27.x** (1.27.5) | Mesin ini masih 1.25.0, sedangkan beberapa library di bawah butuh minimal 1.26 |
| PostgreSQL | **18.x** (`postgres:18.7-alpine`) | Punya `uuidv7()` bawaan. Versi 19 baru rilis November 2026, jadi ditunda dulu. |
| Redis | **8.12.x** (`redis:8.12.2-alpine`) | Hanya memakai perintah dasar dan Lua |
| Kafka | **4.3.x** (`apache/kafka:4.3.2`) | Hanya KRaft. Versi 4.4 masih di patch `.0`. |
| Mailpit | **1.35.x** (`axllent/mailpit:v1.35.1`) | Penangkap email lokal, tidak ada email yang benar-benar terkirim |
| Docker + Compose | Docker 29 sudah terpasang | Untuk lingkungan lokal |

## 3. Library Go

| Kebutuhan | Library | Versi | Alasan |
| :--- | :--- | :---: | :--- |
| HTTP | `gin-gonic/gin` | v1.12.0 | Sesuai PRD |
| gRPC | `google.golang.org/grpc` | v1.86.0 | Sesuai PRD |
| Protobuf | `google.golang.org/protobuf` | v1.36.12 | Sesuai PRD |
| PostgreSQL | `jackc/pgx/v5` + `pgxpool` | v5.13.0 | Pool dan health check bawaan |
| Redis | `redis/go-redis/v9` | v9.24.1 | Sesuai PRD |
| Kafka | `IBM/sarama` | v1.62.0 | Salah satu dari dua opsi PRD; rilisnya lebih baru daripada `segmentio/kafka-go` (v0.4.51) |
| JWT | `golang-jwt/jwt/v5` | v5.4.0 | RS256, validasi claim |
| Password | `golang.org/x/crypto/argon2` | v0.62.0 | Argon2id |
| Validasi | Ditulis di `internal/domain` tiap service | – | Aturannya sedikit, jadi `go-playground/validator` dari PRD tidak dipakai |
| Config | `caarlos0/env/v11` | v11.4.2 | Hanya butuh environment variable, jadi Viper berlebihan |
| Email | `net/smtp` | Bawaan Go | Di belakang interface `Mailer` agar mudah diganti |
| UUID | `google/uuid` | v1.6.0 | UUIDv7 di sisi aplikasi |
| Logging | `log/slog` | Bawaan Go | Tanpa dependensi tambahan |
| Test integrasi | `testcontainers-go` | v0.45.0 | PostgreSQL, Redis, Kafka asli saat test |

**Dependency injection:** constructor manual. Opsi Google Wire di PRD v1.0 dicoret karena repositorinya sudah diarsipkan; rilis terakhirnya v0.7.0, Agustus 2025.

## 4. Tool pengembangan

| Tool | Versi | Kegunaan |
| :--- | :---: | :--- |
| `buf` | v1.76.0 | Generate, lint, dan cek kompatibilitas proto |
| `protoc-gen-go` / `protoc-gen-go-grpc` | v1.36.12 / v1.6.2 | Plugin kode Go |
| `golang-migrate` | v4.20.1 | Migrasi SQL |
| `golangci-lint` | v2.16.0 | Lint, termasuk `gosec` dan `depguard` |
| `govulncheck` | v1.11.0 | Cek kerentanan dependensi |

Versi tool dikunci di repo agar hasil generate sama di semua mesin.

## 5. Yang perlu disiapkan sebelum coding

- [ ] Go 1.27.x
- [ ] Port lokal kosong: 18080 (gateway), 18090 (fakepay), 18025 dan 11025 (Mailpit), 50051–50056 (gRPC), 15432 (PostgreSQL), 16379 (Redis), 19092 (Kafka)
- [ ] Pasangan kunci RSA untuk JWT lokal, dibuat lewat `make keys` dan tidak di-commit
- [ ] Jawaban atas pertanyaan terbuka di [README](README.md#pertanyaan-terbuka)

## 6. Belum dibutuhkan di MVP

Elasticsearch (pencarian cukup dengan full-text search PostgreSQL), workflow engine seperti Temporal, Kubernetes, service mesh, API gateway pihak ketiga, PgBouncer, Schema Registry, dan OpenTelemetry Collector.
