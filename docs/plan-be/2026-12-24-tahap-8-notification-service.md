# Tahap 8: notification-service

- **Tanggal**: 2026-12-24
- **Status**: Draft
- **Prasyarat**: Tahap 7
- **Semua tahap**: [README](README.md)

## 1. Tujuan dan cakupan

User menerima email saat pesanannya dikonfirmasi, kedaluwarsa, atau dananya dikembalikan.

- **Termasuk**: Consumer, worker pengirim, tiga template, `GetContact`.
- **Tidak termasuk**: Email pengingat, verifikasi email, push notification, pilihan berhenti berlangganan.

Rancangan: [04 §11](../pre-coding/04-database.md#11-skema-notification_db), [03 §11](../pre-coding/03-data-flow.md#11-mengirim-notifikasi).

## 2. File

| File | Isi |
| :--- | :--- |
| `services/notification-service/` | Struktur service tanpa API bisnis |
| `notification-service/internal/delivery/consumer/` | Tiga topik |
| `notification-service/internal/delivery/job/` | Worker pengirim |
| `notification-service/internal/infrastructure/mailer/` | Adapter SMTP |
| `notification-service/internal/template/` | Template teks dan HTML, ditanam dengan `embed` |
| `user-service` | RPC `GetContact`, dengan fallback `GetAccount` seperti `GetMe` |

## 3. Langkah

- [ ] **1. `GetContact`** dan allowlist pemanggilnya.
- [ ] **2. Rangka service, migrasi, consumer.** Payload disimpan, email belum dikirim.
- [ ] **3. Mailer dan template.** HTML memakai `html/template`, supaya judul event dari organizer tidak bisa menyisipkan HTML.
- [ ] **4. Worker.** Klaim dengan mengundurkan `next_attempt_at`, kirim di luar transaksi, lalu tandai `sent`. Maksimal 10 percobaan.
- [ ] **5. Retensi** 90 hari.

## 4. Isi email

| Jenis | Isi |
| :--- | :--- |
| `booking_confirmed` | Judul event, jumlah tiket, tautan ke pesanan |
| `booking_expired` | Judul event, penjelasan bahwa stok sudah dilepas |
| `payment_refunded` | Jumlah dana, tautan ke pesanan |

Kode tiket tidak dicantumkan. Alamat email tidak disimpan di `notification_db`, hanya diambil saat mengirim.

## Kasus uji

| Yang diuji | Jenis | Cara |
| :--- | :--- | :--- |
| Event ganda | Integrasi | Satu baris, satu email |
| SMTP mati | Integrasi | Dicoba lagi, terkirim setelah pulih |
| Dua worker | Integrasi | Satu email per notifikasi |
| Batas percobaan | Unit | Setelah 10 kali menjadi `failed` dan tercatat di log |
| Judul berbahaya | Unit | `<script>` tampil sebagai teks; baris baru tidak bisa menambah header email |
| Tidak ada kode tiket | Unit | Diperiksa pada ketiga template |
| Service mati | E2E | Pemesanan dan pembayaran tetap berhasil |

## Selesai jika

- [ ] Ketiga email muncul di Mailpit lewat alur E2E
- [ ] Kriteria Milestone 8 di PRD lulus

## Risiko

- **Email ganda masih mungkin** jika proses mati tepat setelah mengirim. Ini sudah diterima dalam rancangan.
