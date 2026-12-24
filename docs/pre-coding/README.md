# Dokumen Pre-Coding: Platform Pemesanan Tiket Event

Turunan teknis dari [PRD v2.0](../prd.md). Belum ada kode; dokumen ini menjadi acuan sebelum implementasi dimulai.

| Dokumen | Isi |
| :--- | :--- |
| [01 — Kebutuhan project](01-kebutuhan-project.md) | Service, versi teknologi, library, tool |
| [02 — Arsitektur](02-arsitektur.md) | Batas service, struktur repo, keputusan |
| [03 — Data flow](03-data-flow.md) | Alur auth, pemesanan, saga pembayaran, kegagalan |
| [04 — Database](04-database.md) | ERD, skema SQL enam database, transaksi |
| [05 — Kontrak API](05-api-contract.md) | REST, gRPC, event, kode error |
| [06 — Security](06-security.md) | Token, cookie, role, webhook, ancaman, secret |
| [07 — Infrastruktur](07-infrastruktur.md) | Compose, pool, Redis, Kafka, environment variable |
| [08 — Observability & testing](08-observability-testing.md) | Log, health check, kasus uji |
| [09 — Rencana implementasi](09-rencana-implementasi.md) | Tahapan, syarat selesai, risiko |

Jika isinya bertentangan, PRD berlaku untuk **apa** yang dibangun dan dokumen ini untuk **bagaimana** membangunnya.

## Istilah

| Istilah | Arti |
| :--- | :--- |
| Event (konser) | Acara yang tiketnya dijual, data milik event-service |
| Event Kafka | Pesan antar-service, misalnya `booking.confirmed` |
| Booking / pesanan | Permintaan tiket oleh user, bisa berisi beberapa tiket |
| Menahan stok | Stok disisihkan sementara menunggu pembayaran |

## Pertanyaan terbuka

Desain memakai nilai default di bawah. Hanya yang jawabannya berbeda yang perlu diubah.

| # | Pertanyaan | Default sekarang | Dampak jika berubah |
| :---: | :--- | :--- | :--- |
| 1 | Tiket per kategori atau memilih nomor kursi? | Per kategori dengan kuota | Perlu denah, tabel kursi, dan lock per kursi |
| 2 | Provider pembayaran apa yang dipakai nanti? | Simulasi, tanpa uang sungguhan | Adapter baru dan akun merchant |
| 3 | Berapa lama stok ditahan dan berapa batas tiket? | 10 menit, 4 tiket per pesanan | Hanya konfigurasi dan satu constraint |
| 4 | Bagaimana seseorang menjadi organizer? | Diberikan lewat perintah admin | Alur pendaftaran dan persetujuan |
| 5 | Apakah frontend dan API berada di *site* yang sama? | Ya, `SameSite=Lax` | Perlu `SameSite=None` |
| 6 | Apakah refresh ganda (banyak tab) cukup ditangani client? | Ya, reuse ketat | Perlu masa tenggang di server |
| 7 | Apakah logout harus langsung mematikan access token? | Tidak, maksimal 15 menit | Perlu blacklist Redis |
| 8 | Apakah email harus diverifikasi sebelum memesan? | Tidak | Status akun baru dan email verifikasi |
| 9 | Di mana produksi berjalan? | Belum ditentukan | Cara mengelola sertifikat mTLS dan secret |
