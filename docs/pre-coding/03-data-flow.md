# 03 — Data Flow

Detail kontrak ada di [05-api-contract.md](05-api-contract.md), detail query di [04-database.md](04-database.md).

## 1. Request terproteksi: `GET /users/me`

Profil dibuat dari event Kafka, jadi bisa belum ada beberapa saat setelah register. Jika profil belum ada, user-service mengambil data dari auth-service lewat gRPC. Alur ini sekaligus menjadi contoh komunikasi sinkron antar-service.

```mermaid
sequenceDiagram
    autonumber
    participant C as Client
    participant G as Gateway
    participant R as Redis
    participant U as user-service
    participant A as auth-service
    participant D as user_db

    C->>G: GET /api/v1/users/me + Bearer JWT
    G->>G: Buat request ID, verifikasi JWT
    G->>R: Cek rate limit
    G->>U: GetMe + metadata x-user-id
    U->>R: Cek cache profil
    alt Cache ada
        R-->>U: Profil
    else Cache kosong
        U->>D: SELECT profil
        opt Profil belum ada
            U->>A: GetAccount(user_id)
            A-->>U: Data akun
            U->>D: INSERT ... ON CONFLICT DO NOTHING
        end
        U->>R: Simpan cache, TTL 5 menit
    end
    U-->>G: Profil
    G-->>C: 200
```

## 2. Register dan event `user.registered`

```mermaid
sequenceDiagram
    autonumber
    participant C as Client
    participant G as Gateway
    participant A as auth-service
    participant D as auth_db
    participant K as Kafka
    participant U as user-service
    participant P as user_db

    C->>G: POST /api/v1/auth/register
    G->>G: Rate limit dan validasi
    G->>A: Register
    A->>A: Hash password (Argon2id)
    A->>D: Satu transaksi: INSERT users + outbox_events
    A-->>G: user_id
    G-->>C: 201
    Note over A,K: Asinkron, setelah commit
    A->>D: Relay mengklaim outbox
    A->>K: Publish user.registered
    A->>D: Tandai published_at
    K->>U: Consume
    U->>P: INSERT ... ON CONFLICT DO NOTHING
    U->>K: Commit offset
```

**Kenapa outbox?** Jika service menulis ke DB lalu langsung publish ke Kafka, kegagalan di antara keduanya membuat user tersimpan tetapi event-nya hilang. Dengan outbox, register tetap berhasil walau Kafka sedang mati, dan event menyusul.

## 3. Login

```mermaid
sequenceDiagram
    autonumber
    participant C as Client
    participant G as Gateway
    participant A as auth-service
    participant D as auth_db

    C->>G: POST /api/v1/auth/login
    G->>G: Rate limit per IP dan per email
    G->>A: Login
    A->>D: Cari user berdasarkan email
    A->>A: Verifikasi password (pakai hash tiruan jika user tidak ada)
    alt Salah atau akun nonaktif
        A-->>G: UNAUTHENTICATED
        G-->>C: 401 INVALID_CREDENTIALS
    else Benar
        A->>D: INSERT refresh_token (hash, family baru)
        A->>A: Tandatangani JWT RS256
        A-->>G: Access token + refresh token
        G-->>C: 200, JWT di body, refresh token di cookie
    end
```

## 4. Refresh dan deteksi *reuse*

```mermaid
sequenceDiagram
    autonumber
    participant C as Client
    participant G as Gateway
    participant A as auth-service
    participant D as auth_db

    C->>G: POST /api/v1/auth/refresh (cookie saja)
    G->>G: Cek Origin dan rate limit
    G->>A: Refresh(refresh_token)
    A->>A: SHA-256(token)
    A->>D: BEGIN, lock family, pakai token lama satu kali
    alt Token valid
        A->>D: INSERT token baru di family yang sama, COMMIT
        A-->>G: Pasangan token baru
        G-->>C: 200 + cookie baru
    else Token sudah pernah dipakai
        A->>D: Revoke seluruh family, COMMIT
        A->>A: Log keamanan refresh_token_reuse
        A-->>G: UNAUTHENTICATED
        G-->>C: 401 + hapus cookie
    else Tidak ada atau kedaluwarsa
        A-->>G: UNAUTHENTICATED
        G-->>C: 401 + hapus cookie
    end
```

**Konsekuensi untuk client:** dua refresh bersamaan dengan cookie yang sama akan terbaca sebagai *reuse* dan mengakhiri sesi. Client wajib menjalankan satu refresh saja pada satu waktu, termasuk antar-tab (misalnya dengan Web Locks API).

## 5. Logout

1. Gateway memeriksa Origin, membaca cookie, lalu memanggil `Logout`.
2. auth-service me-lock family lalu mencabut semua token di dalamnya.
3. Gateway menghapus cookie dengan `Path` yang sama, lalu membalas `204`.

Jika auth-service tidak bisa dihubungi, gateway membalas `503` dan **tidak** menghapus cookie, supaya client bisa mencoba lagi dan tidak mengira sesi sudah dicabut. Access token yang sudah terbit tetap berlaku sampai habis, maksimal 15 menit.

## 6. Kegagalan di consumer

```mermaid
flowchart TD
    A[Terima pesan] --> B{Payload valid?}
    B -- Tidak --> D[Kirim ke DLQ]
    B -- Ya --> C[Proses]
    C --> E{Hasil}
    E -- Sukses --> F[Commit offset]
    E -- "DB tidak tersedia" --> G[Tunggu dengan backoff] --> C
    E -- "Error lain, percobaan < 5" --> H[Backoff + jitter] --> C
    E -- "Error lain, percobaan ke-5" --> D
    D --> I{DLQ berhasil?}
    I -- Ya --> F
    I -- Tidak --> J[Jangan commit, coba lagi]
    J --> D
```

Saat DB mati, pesan ditahan dan tidak dibuang ke DLQ. Kalau tidak, gangguan singkat akan memindahkan semua pesan sehat ke DLQ.

Aturan ini berlaku untuk semua consumer di semua service.

## 7. Memesan tiket: alur sukses

```mermaid
sequenceDiagram
    autonumber
    participant C as Client
    participant G as Gateway
    participant B as booking-service
    participant P as payment-service
    participant V as Provider bayar
    participant K as Kafka
    participant N as notification-service

    C->>G: POST /bookings + Idempotency-Key
    G->>B: CreateBooking
    B->>B: Satu transaksi: INSERT booking, tahan stok
    B-->>C: 201 pending_payment, berlaku 10 menit
    C->>G: POST /bookings/{id}/payments
    G->>P: CreatePayment
    P->>B: GetPayableBooking (jumlah dan batas waktu)
    P->>P: INSERT payment pending
    P->>V: Buat tagihan (idempotency key = payment_id)
    P-->>C: checkout_url
    C->>V: Bayar
    V->>G: Webhook bertanda tangan
    G->>P: HandleWebhook (body mentah)
    P->>P: Verifikasi, simpan, tulis outbox
    P-->>V: 200
    P->>K: payment.succeeded
    K->>B: Consume
    B->>B: Satu transaksi: confirmed, reserved ke sold, terbitkan tiket
    B->>K: booking.confirmed
    K->>N: Consume, kirim email
    C->>G: GET /bookings/{id}
    G-->>C: confirmed + tiket
```

Status pesanan hanya berubah karena webhook yang terverifikasi, bukan karena client kembali dari halaman pembayaran.

## 8. Saga: siklus pesanan dan pembayaran

```mermaid
stateDiagram-v2
    state "Pesanan (booking-service)" as BK {
        [*] --> pending_payment
        pending_payment --> confirmed: payment.succeeded
        pending_payment --> expired: lewat 10 menit
        pending_payment --> cancelled: dibatalkan user
    }
    state "Pembayaran (payment-service)" as PY {
        [*] --> pending
        pending --> succeeded: webhook berhasil
        pending --> failed: webhook gagal
        pending --> review_required: jumlah tidak cocok
        review_required --> refund_pending: keputusan admin
        pending --> expired_payment: lewat batas waktu
        failed --> succeeded: webhook terlambat
        expired_payment --> succeeded: webhook terlambat
        failed --> refund_pending: ada pembayaran aktif lain
        expired_payment --> refund_pending: ada pembayaran aktif lain
        succeeded --> refund_pending: booking.payment_rejected
        refund_pending --> refunded: provider mengonfirmasi
    }
```

(`expired_payment` di diagram adalah status `expired` pada tabel `payments`.)

Pola yang dipakai adalah **choreography**: tidak ada koordinator pusat, setiap service bereaksi terhadap event. Dengan dua service inti di dalam saga, cara ini lebih sederhana daripada orchestrator. Kalau langkahnya bertambah (misalnya voucher atau pengiriman), pilihan ini perlu ditinjau ulang.

## 9. Alur gagal

| Kejadian | Yang terjadi |
| :--- | :--- |
| Stok habis | `409 TICKETS_UNAVAILABLE`, tidak ada data yang tersimpan |
| Pembayaran gagal | Stok tetap ditahan, user boleh mencoba lagi sampai batas waktu |
| Batas waktu habis | Job mengubah pesanan menjadi `expired`, stok dilepas, email dikirim |
| User membatalkan | Status `cancelled`, stok langsung dilepas |
| **Bayar setelah pesanan berakhir** | booking-service menolak lewat `booking.payment_rejected`, lalu payment-service me-refund |
| **Bayar dua kali** | Pembayaran kedua di-refund otomatis |
| Webhook dikirim berulang | Ditolak primary key `payment_webhook_events`, tanpa efek |
| Webhook tidak pernah datang | Job rekonsiliasi menanyakan status semua pembayaran `pending` ke provider setiap 1 menit, juga sebelum batas waktunya habis, supaya pesanan masih sempat dikonfirmasi. Selama provider masih menerima uang, pembayaran tetap dipantau. |
| Provider gagal saat membuat tagihan | `503`. Permintaan berikutnya memakai `payment_id` yang sama, jadi tagihan tidak ganda. |
| Provider gagal saat refund | Dicoba lagi dengan backoff. Setelah 10 kali gagal, `next_refund_at` dikosongkan dan error dicatat; admin melanjutkannya dengan `make payment-retry-refund`. |
| **Jumlah bayar tidak cocok** | Status `review_required`, tiket tidak terbit, user tidak bisa membayar lagi. Admin me-refund jumlah yang diterima dengan `make payment-refund-review`. |
| **Sudah bayar, tiket belum terbit** | Job memeriksa setiap 4 menit dan mencatat error jika lebih dari 15 menit. Penyebab yang mungkin adalah pesan di DLQ, yang bisa diputar ulang. |

### Pembayaran terlambat

```mermaid
sequenceDiagram
    autonumber
    participant V as Provider bayar
    participant P as payment-service
    participant K as Kafka
    participant B as booking-service
    participant N as notification-service

    Note over B: Pesanan sudah expired, stok sudah dilepas
    V->>P: Webhook berhasil (lewat gateway)
    P->>K: payment.succeeded
    K->>B: Consume
    B->>B: Status bukan pending_payment
    B->>K: booking.payment_rejected
    K->>P: Consume, status refund_pending
    P->>V: Refund (idempotency key = payment_id)
    P->>K: payment.refunded
    K->>N: Kirim email refund
```

## 10. Mempublikasikan event

1. Organizer membuat event `draft`, mengisi jenis tiket, lalu memanggil `publish`.
2. event-service memeriksa role, kepemilikan, dan kelengkapan, lalu mengubah status dan menulis outbox.
3. booking-service menerima `event.published` dan membuat `ticket_inventory` (`ON CONFLICT DO NOTHING`).

Di antara langkah 2 dan 3 ada jeda singkat. Selama itu event sudah terlihat, tetapi pemesanan dijawab `TICKETS_UNAVAILABLE`.

## 11. Mengirim notifikasi

1. Consumer menyimpan baris `notifications` (`ON CONFLICT DO NOTHING`), lalu commit offset.
2. Worker mengambil baris `pending`, mengambil email lewat `GetContact`, lalu mengirim.
3. Jika gagal, dicoba lagi dengan backoff sampai 10 kali, lalu status menjadi `failed`.

Jika proses mati tepat setelah email terkirim tetapi sebelum dicatat, email bisa terkirim dua kali. Ini diterima, karena lebih baik daripada email yang hilang.

## 12. Jika dependensi mati

| Yang mati | Dampak |
| :--- | :--- |
| Redis | Cache dilewati. Rate limit pindah ke limiter lokal per instance. |
| Kafka | Register, pemesanan, dan webhook tetap berjalan; event menunggu di outbox. Konfirmasi pesanan tertunda sampai Kafka pulih. |
| auth-service / `auth_db` | Register, login, refresh, logout gagal `503`. JWT yang masih berlaku tetap diterima. |
| user-service | `/users/me` gagal `503`, email tertunda, fitur lain tetap normal. |
| event-service | Daftar dan detail event gagal `503`, karena cache detail berada di dalam event-service. Pemesanan tetap bisa. |
| booking-service | Pemesanan gagal `503`. Webhook tetap diterima. |
| payment-service | Pembayaran gagal `503`. Provider mengirim ulang webhook, dan rekonsiliasi menutup sisanya. |
| notification-service | Email tertunda, tidak ada yang hilang. |
| `user_db` | `/users/me` hanya berhasil untuk profil yang ada di cache. |
