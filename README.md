# golang-microservices

Platform pemesanan tiket event berbasis microservices, dibangun dengan Go, Gin, gRPC, PostgreSQL, Redis, dan Kafka.

> **Status:** Tahap 7, payment-service. User bisa membayar lewat provider simulasi (tanpa uang sungguhan) dan menerima tiket. Pembayaran yang terlambat, ganda, atau ditolak dikembalikan. Berikutnya notification-service.

## Prasyarat

- Go 1.21 atau lebih baru. Versi yang dipakai project (lihat `toolchain` di `go.mod`) diunduh otomatis.
- GNU Make dan Git
- Docker dengan Compose
- OpenSSL dan Bash
- Compiler C (misalnya `gcc`), dibutuhkan race detector saat test

## Menjalankan

```bash
make up          # membuat .env, menyalakan PostgreSQL, Redis, Kafka, dan Mailpit
make migrate-up  # membuat tabel
make keys        # membuat kunci JWT lokal, cukup sekali
make run-auth    # di terminal terpisah
make run-user    # di terminal terpisah
make run-event   # di terminal terpisah
make run-booking # di terminal terpisah
make run-payment # di terminal terpisah
make run-fakepay # di terminal terpisah, provider pembayaran simulasi
make run-gateway # di terminal terpisah, http://127.0.0.1:18080
```

Setelah mengambil versi baru, jalankan lagi `make up` dan `make migrate-up` untuk membuat topik dan tabel yang baru, lalu salin variabel baru dari `.env.example` ke `.env` jika ada.

Hentikan service dengan `Ctrl+C` dan dependensi dengan `make down`. Email lokal bisa dilihat di http://localhost:18025. Jika ada port yang bentrok, ubah di `.env`.

### Memakai PostgreSQL dan Redis yang sudah ada

Secara bawaan keduanya berjalan di container. Untuk memakai server yang sudah ada di komputer Anda (PostgreSQL 16 ke atas, dan `psql` terpasang):

1. Jalankan `make env`, lalu di `.env` kosongkan `COMPOSE_PROFILES` dan isi `DB_HOST`, `DB_PORT`, `POSTGRES_USER`, `POSTGRES_PASSWORD`, `REDIS_ADDR`, `REDIS_PASSWORD`, serta `REDIS_DB` yang belum dipakai.
2. Jalankan `make db-setup` sekali. Perintah ini hanya membuat database dan role milik project ini.
3. Lanjutkan dengan `make up` dan `make migrate-up`.

## Perintah

| Perintah | Fungsi |
| :--- | :--- |
| `make help` | Menampilkan semua perintah |
| `make build` | Mengompilasi semua paket |
| `make test` | Menjalankan unit test dengan race detector |
| `make test-integration` | Menjalankan test integrasi dan E2E dengan container PostgreSQL, Redis, dan Kafka |
| `make load` | Mengukur kecepatan penjualan satu kategori tiket yang diperebutkan |
| `make dlq-list [GROUP=...]` | Menghitung pesan yang gagal diproses, atau menampilkan rinciannya untuk satu consumer group |
| `make dlq-replay GROUP=...` | Mengirim ulang pesan gagal ke consumer group itu, setelah penyebabnya diperbaiki |
| `make grant-organizer EMAIL=...` | Memberi role organizer setelah konfirmasi, berlaku setelah user refresh atau login lagi. Dibatalkan dengan `make revoke-organizer` |
| `make payment-refund-review ID=... OPERATOR=... REASON=...` | Mengembalikan pembayaran yang jumlahnya tidak cocok, setelah konfirmasi |
| `make payment-retry-refund ID=... OPERATOR=... REASON=...` | Melanjutkan refund yang berhenti setelah 10 kali gagal |
| `make keys` | Membuat kunci JWT lokal di `secrets/jwt` |
| `make migrate-new SERVICE=auth NAME=...` | Membuat berkas migrasi kosong |
| `make migrate-down SERVICE=auth` | Membatalkan migrasi terakhir |
| `make reset` | Menghapus semua data lokal project ini |
| `make proto` | Membuat ulang kode Go di `gen/` setelah file proto diubah |
| `make certs` | Membuat sertifikat untuk mencoba mTLS di lokal |
| `make lint` | Memeriksa format, kualitas kode, dan aturan dependensi |
| `make fmt` | Merapikan format kode |
| `make vuln` | Memeriksa kerentanan dependensi |
| `make tidy` | Merapikan `go.mod` |

`make lint` dan `make vuln` mengunduh dan mengompilasi tool-nya saat pertama kali dijalankan, jadi butuh waktu lebih lama.

## Dokumentasi

- [PRD](docs/prd.md)
- [Rancangan teknis](docs/pre-coding/README.md)
- [Rencana per tahap](docs/plan-be/README.md)
