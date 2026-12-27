# 09 — Rencana Implementasi

Urutan mengikuti milestone PRD. Setiap tahap harus lulus syarat selesainya sebelum lanjut, dan setiap tahap menghasilkan sesuatu yang bisa dijalankan.

Rincian langkah, file, dan kasus uji setiap tahap ada di [docs/plan-be](../plan-be/README.md).

```mermaid
flowchart LR
    T0[0 Kerangka] --> T1[1 Infrastruktur] --> T2[2 gRPC] --> T3[3 Auth dan user]
    T3 --> T4[4 Outbox dan Kafka] --> T5[5 Event] --> T6[6 Booking] --> T7[7 Payment] --> T8[8 Notification] --> T9[9 Siap dipakai]
```

## Tahap 0 — Kerangka repo

- [ ] Go 1.27.x, `go.mod`, struktur folder
- [ ] Makefile, `golangci-lint` dengan `depguard`, `.env.example`
- [ ] CI dasar

**Selesai jika:** `make lint` dan `make test` lulus di mesin baru dan di CI.

## Tahap 1 — Fondasi dan infrastruktur (Milestone 1)

- [ ] `docker-compose.yml`, script init DB, `kafka-init`, Mailpit
- [ ] `pkg/config`, `pkg/logger`, `pkg/lifecycle`, `pkg/apperror`
- [ ] Koneksi pgxpool, Redis, dan Kafka
- [ ] Migrasi `auth_db` dan `user_db`

**Selesai jika:** semua healthcheck hijau, migrasi bisa `up` → `down` → `up`, dan `SIGTERM` menutup semua koneksi.

## Tahap 2 — Protobuf dan komunikasi (Milestone 2)

- [ ] File proto auth dan user, konfigurasi `buf`, `make proto`
- [ ] `pkg/grpcx`: interceptor, metadata, health, mTLS, allowlist pemanggil
- [ ] Kerangka gateway: router, middleware, pemetaan error, health check

**Selesai jika:** request REST sampai ke kedua service dengan `request_id` yang sama di semua log.

## Tahap 3 — Auth dan user (Milestone 3)

- [ ] Register, login, rotasi, deteksi reuse, logout
- [ ] Middleware JWT dan role, pemeriksaan Origin, CORS, rate limit
- [ ] `GetAccount`, `GET /users/me`, `make grant-organizer`

**Selesai jika:** kasus rotasi, reuse, cookie, JWT, dan CSRF di [08](08-observability-testing.md#6-kasus-uji-wajib) lulus.

## Tahap 4 — Outbox dan Kafka (Milestone 4)

- [ ] `pkg/outbox` dan `pkg/kafkax`, termasuk retry dan DLQ
- [ ] `user.registered` dari auth-service ke user-service
- [ ] Cache profil dan job retensi

**Selesai jika:** pengujian Kafka mati, event ganda, dan DLQ lulus. Kedua package ini dipakai semua tahap berikutnya, jadi harus kokoh dulu.

## Tahap 5 — event-service (Milestone 5)

- [ ] Event draft, jenis tiket, publikasi
- [ ] Daftar, pencarian, detail, cache
- [ ] Pemeriksaan role dan kepemilikan

**Selesai jika:** organizer bisa mempublikasikan event, publik bisa menemukannya, dan organizer lain tidak bisa mengubahnya.

## Tahap 6 — booking-service (Milestone 6)

- [ ] Consumer `event.published`
- [ ] Membuat, melihat, dan membatalkan pesanan, dengan idempotency key
- [ ] Job kedaluwarsa
- [ ] Uji rebutan stok dan uji beban awal

**Selesai jika:** kasus rebutan stok, idempotensi, dan kedaluwarsa lulus, dan pemeriksaan stok selalu kosong.

## Tahap 7 — payment-service (Milestone 7)

- [ ] Interface `PaymentProvider` dan `tools/fakepay`
- [ ] Membuat tagihan, webhook, `payment.succeeded`
- [ ] Konfirmasi pesanan dan penerbitan tiket di booking-service
- [ ] Penolakan, refund, rekonsiliasi

**Selesai jika:** alur sukses, bayar terlambat, bayar dua kali, dan webhook hilang semuanya lulus.

## Tahap 8 — notification-service (Milestone 8)

- [ ] Consumer, worker, template email
- [ ] `GetContact` di user-service

**Selesai jika:** ketiga jenis email muncul di Mailpit, dan tidak ganda saat event dikirim dua kali.

## Tahap 9 — Siap dipakai

- [ ] Dockerfile per service
- [ ] E2E untuk semua kriteria penerimaan
- [ ] Checklist di [06-security.md](06-security.md#13-checklist-sebelum-rilis)
- [ ] README: cara menjalankan dan cara menambah service baru

**Selesai jika:** developer baru bisa memesan tiket di lokal hanya dengan mengikuti README.

## Risiko

| Risiko | Penanganan |
| :--- | :--- |
| Cakupan terlalu besar | Tahap 0–4 sudah berguna sebagai boilerplate. Berhenti di tahap mana pun tetap menghasilkan sesuatu yang utuh. |
| Stok atau pembayaran salah hitung | Constraint database, uji bersamaan, query pemeriksaan stok |
| Pencabutan family ikut ter-rollback | Test integrasi membaca ulang DB setelah error |
| Refresh ganda dari banyak tab mengakhiri sesi | Dokumentasikan untuk frontend; masa tenggang bisa ditambah nanti |
| Banyak proses berat di laptop | Batasi heap Kafka; jalankan hanya service yang sedang dikerjakan |
| Kode berulang antar-service | Hal teknis masuk `pkg/`; logika bisnis tetap terpisah |
