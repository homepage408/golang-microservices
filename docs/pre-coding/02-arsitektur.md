# 02 — Arsitektur

## 1. Gambaran sistem

```mermaid
flowchart TD
    C[Client Web/Mobile] -->|REST| G[gateway - Gin]
    V[Provider bayar / fakepay] -->|webhook| G
    G -->|gRPC| A[auth-service]
    G -->|gRPC| U[user-service]
    G -->|gRPC| E[event-service]
    G -->|gRPC| B[booking-service]
    G -->|gRPC| P[payment-service]
    U -->|GetAccount| A
    P -->|GetPayableBooking| B
    N[notification-service] -->|GetContact| U
    P -->|tagihan, refund| V
    A & E & B & P -->|outbox| K[[Kafka]]
    K --> U & B & P & N
    N --> M[SMTP / Mailpit]
```

Panah gRPC antar-service sengaja sedikit dan tidak ada yang melingkar. Perubahan status antar-service berjalan lewat Kafka.

| Service | Database | Redis | Kafka |
| :--- | :--- | :--- | :--- |
| gateway | – | Rate limit | – |
| auth-service | `auth_db` | – | Producer |
| user-service | `user_db` | Cache profil | Consumer |
| event-service | `event_db` | Cache detail event | Producer |
| booking-service | `booking_db` | – | Producer, consumer |
| payment-service | `payment_db` | – | Producer, consumer |
| notification-service | `notification_db` | – | Consumer |

Semua consumer juga menjadi producer untuk DLQ-nya sendiri.

## 2. Batas service

| Service | Pemilik keputusan | Bukan tanggung jawabnya |
| :--- | :--- | :--- |
| event-service | Isi event, harga, kuota awal | Sisa stok |
| booking-service | Sisa stok, status pesanan, penerbitan tiket | Cara membayar |
| payment-service | Status uang, refund | Apakah pesanan masih sah |
| notification-service | Pengiriman email | Kapan sesuatu terjadi |

**Kenapa stok dan pesanan disatukan?** Jika dipisah, setiap pemesanan butuh koordinasi dua database untuk satu aturan: tidak boleh menjual melebihi stok. Dalam satu service, aturan itu cukup dijaga satu transaksi.

## 3. Struktur repository

Satu Go module untuk seluruh repo: `github.com/homepage408/golang-microservices`.

```text
.
├── go.mod
├── Makefile
├── buf.yaml / buf.gen.yaml
├── docker-compose.yml
├── .env.example
├── proto/                      # auth, user, event, booking, payment, events (masing-masing v1)
├── gen/                        # hasil generate, di-commit
├── pkg/
│   ├── apperror/               # kode error dan pemetaan gRPC/HTTP
│   ├── backoff/                # jeda antar percobaan ulang
│   ├── config/                 # pembacaan env
│   ├── events/                 # nama topik dan consumer group
│   ├── grpcx/                  # interceptor, client dan server gRPC
│   ├── jobs/                   # pekerjaan berkala, misalnya hapus data lama
│   ├── jwtx/                   # tanda tangan dan verifikasi JWT
│   ├── kafkax/                 # client, producer, consumer, retry, DLQ
│   ├── lifecycle/              # start dan shutdown berurutan
│   ├── logger/                 # slog + redaksi
│   ├── migrator/               # menjalankan migrasi SQL
│   ├── outbox/                 # penulisan dan relay outbox
│   ├── postgres/               # connection pool
│   ├── redisx/                 # client Redis
│   ├── requestid/              # ID penelusuran request
│   └── testkit/                # container untuk test integrasi
├── services/
│   ├── gateway/
│   │   ├── cmd/main.go
│   │   └── internal/
│   │       ├── config/
│   │       ├── client/         # adapter gRPC ke service lain
│   │       ├── delivery/http/  # router, handler, middleware
│   │       ├── ratelimit/
│   │       └── container/
│   ├── booking-service/        # contoh susunan lengkap
│   │   ├── cmd/main.go
│   │   ├── migrations/
│   │   └── internal/
│   │       ├── config/
│   │       ├── domain/         # Booking, transisi status, error domain
│   │       ├── usecase/        # logika bisnis + interface port
│   │       ├── repository/
│   │       ├── delivery/
│   │       │   ├── grpc/
│   │       │   ├── consumer/   # event.published, payment.succeeded
│   │       │   └── job/        # kedaluwarsa, retensi
│   │       ├── infrastructure/
│   │       └── container/
│   ├── auth-service/
│   ├── user-service/
│   ├── event-service/
│   ├── payment-service/        # + infrastructure/provider/
│   └── notification-service/
├── deploy/                     # script init database
├── scripts/
├── tools/                      # migrate, topics, dlq, fakepay
├── test/                       # integration, e2e
└── docs/
```

Folder hanya dibuat jika dipakai. Folder `internal/` membuat compiler Go menolak impor antar-service, jadi batas service dijaga otomatis.

## 4. Aturan dependensi

```mermaid
flowchart LR
    D[delivery] --> UC[usecase]
    RP[repository / infrastructure] --> UC
    UC --> DM[domain]
    CT[container] --> D
    CT --> RP
```

- `domain` tidak mengimpor Gin, gRPC, pgx, Redis, atau Kafka.
- Interface didefinisikan di `usecase`, yaitu di sisi pemakainya, dan hanya untuk batas nyata: repository, cache, publisher, token signer, payment provider, mailer, jam.
- Handler, consumer, dan job hanya memvalidasi, memanggil usecase, dan memetakan hasil.
- Aturan ini diperiksa `depguard` di CI.
- Gateway tidak punya `domain` atau `usecase`, karena tidak berisi logika bisnis.
- `pkg/` hanya berisi hal teknis. Aturan bisnis tidak boleh masuk ke sana.

## 5. Dependency injection dan siklus hidup

`internal/container` membuat semua dependensi satu kali lewat constructor biasa dan mendaftarkan fungsi penutupnya.

**Start:** config → logger → DB/Redis/Kafka → repository → usecase → handler, consumer, job → server. Config yang salah langsung menghentikan proses.

**Shutdown** saat `SIGINT`/`SIGTERM`, dengan batas total 20 detik:

1. Status kesiapan menjadi tidak siap agar tidak menerima trafik baru.
2. Server HTTP/gRPC berhenti menerima request dan menyelesaikan yang berjalan.
3. Consumer menyelesaikan pesan yang sedang diproses lalu commit; job dan outbox relay berhenti.
4. Tutup producer Kafka, Redis, lalu pool DB.

## 6. Keputusan arsitektur

| # | Keputusan | Alternatif | Alasan | Biaya mengubah |
| :---: | :--- | :--- | :--- | :---: |
| 1 | Satu Go module | `go.work` multi-module | Lebih sederhana; `go.work` juga sudah diabaikan `.gitignore` | Sedang |
| 2 | Database per service, satu instance PostgreSQL | Satu database bersama | Kepemilikan data jelas tanpa menambah server | Tinggi |
| 3 | JWT RS256 | HS256 | Gateway tidak perlu memegang kunci penerbit token | Sedang |
| 4 | Outbox | Publish langsung setelah commit | Event tidak hilang saat Kafka mati | Sedang |
| 5 | Saga choreography | Orchestrator atau Temporal | Hanya dua service inti di dalam saga | Sedang |
| 6 | Stok di PostgreSQL dengan update bersyarat | Stok di Redis | Satu sumber kebenaran; cukup untuk beban awal | Sedang |
| 7 | Stok dan pesanan satu service | inventory-service terpisah | Tidak perlu transaksi terdistribusi | Tinggi |
| 8 | Kuota per kategori | Nomor kursi | Jauh lebih sederhana untuk MVP | Tinggi |
| 9 | Harga dan kuota dikunci setelah publikasi | Boleh diubah kapan saja | Salinan di booking-service selalu cocok | Sedang |
| 10 | Provider simulasi di belakang interface | Langsung provider asli | Seluruh alur bisa diuji tanpa akun merchant | Rendah |
| 11 | Fallback `GetAccount` saat profil belum ada | Balas 404 | `/users/me` langsung berhasil setelah register | Rendah |
| 12 | DI manual | Google Wire | Wire sudah diarsipkan | Rendah |
| 13 | Reuse ketat tanpa masa tenggang | Token lama diterima beberapa detik | Sesuai kriteria PRD; client harus mencegah refresh ganda | Rendah |
| 14 | `gen/` di-commit | Generate saat build | Repo langsung bisa di-build; CI memeriksa hasilnya tidak ketinggalan | Rendah |

**Batas keputusan 6:** semua pembeli satu kategori mengantre pada satu baris stok. Kalau pengujian beban menunjukkan ini menjadi hambatan, langkah berikutnya adalah antrean virtual di depan pemesanan, bukan memindahkan stok ke Redis.
