# Tahap 7: payment-service

- **Tanggal**: 2026-12-24
- **Status**: Completed (2026-12-28)
- **Prasyarat**: Tahap 6
- **Semua tahap**: [README](README.md)

## 1. Tujuan dan cakupan

Pembayaran yang sah menghasilkan tiket, dan setiap pembayaran lain berakhir sebagai refund.

- **Termasuk**: Provider simulasi, tagihan, webhook, konfirmasi, penerbitan tiket, refund, rekonsiliasi.
- **Tidak termasuk**: Provider asli, refund atas permintaan user.

Rancangan: [04 §10 dan §12](../pre-coding/04-database.md#124-webhook-pembayaran), [03 §7–9](../pre-coding/03-data-flow.md), [06 §11](../pre-coding/06-security.md#11-pembayaran).

## 2. File

| File | Isi |
| :--- | :--- |
| `proto/payment/v1/` | Kontrak |
| `tools/fakepay/` | Halaman bayar, API tagihan, status, dan refund, serta pengirim webhook |
| `payment-service/internal/usecase/ports.go` | Interface `PaymentProvider` |
| `payment-service/internal/infrastructure/provider/fake/` | Adapter ke fakepay |
| `payment-service/internal/usecase/` | `create.go`, `webhook.go`, `refund.go`, `reconcile.go` |
| `payment-service/internal/delivery/consumer/` | `booking.payment_rejected`, `booking.confirmed` |
| `payment-service/cmd/admin/` | Perintah refund manual |
| `booking-service/internal/usecase/confirm.go` | Konfirmasi dan penerbitan tiket |
| `booking-service/internal/delivery/consumer/` | `payment.succeeded` |
| `gateway/internal/delivery/http/webhook.go` | Meneruskan body mentah |

```go
type PaymentProvider interface {
    CreateCharge(ctx context.Context, req ChargeRequest) (Charge, error)
    GetCharge(ctx context.Context, paymentID string) (Charge, error)
    Refund(ctx context.Context, req RefundRequest) (Refund, error)
    VerifyWebhook(timestamp, signature string, body []byte) (WebhookEvent, error)
}
```

## 3. Langkah

- [x] **1. fakepay.** Tombol bayar, gagal, kirim webhook dua kali, tunda, dan jangan kirim. Mendukung idempotency key seperti provider asli.
- [x] **2. Membuat tagihan.** Ambil jumlah dari booking-service → simpan `pending` → commit → panggil provider → simpan `checkout_url`.
- [x] **3. Webhook.** Verifikasi → satu transaksi untuk event, status, dan outbox → `200`.
- [x] **4. Konfirmasi di booking-service.** Update bersyarat, pindahkan stok, terbitkan tiket, tulis `booking.confirmed`.
- [x] **5. Penolakan.** Tulis `booking.payment_rejected`; payment-service mengubah `succeeded` menjadi `refund_pending`.
- [x] **6. Worker refund.** Klaim dengan lease, panggil provider di luar transaksi, lalu simpan `refunded` dan outbox `payment.refunded`.
- [x] **7. Rekonsiliasi.** Untuk `pending` yang lewat batas waktu, tanya provider, lalu jalankan jalur kode yang sama dengan webhook.
- [x] **8. Penyelesaian.** Consumer `booking.confirmed` mengisi `booking_confirmed_at`; job mencatat pembayaran yang belum terselesaikan.
- [x] **9. Perintah admin.** `payment-retry-refund` dan `payment-refund-review`, wajib dengan operator dan alasan, tercatat di `payment_transitions`.
- [x] **10. Route gateway** untuk pembayaran dan webhook.

## 4. Detail yang mudah salah

- **Webhook bisa datang sebelum `provider_ref` tersimpan.** Pembayaran dicari lewat `payment_id` yang dikirim sebagai referensi merchant.
- **Provider gagal saat membuat tagihan.** Baris `pending` tanpa `checkout_url` dipakai lagi pada permintaan berikutnya, dengan idempotency key yang sama.
- **Webhook terlambat saat ada pembayaran aktif lain.** Lock semua pembayaran untuk pesanan itu, terurut menurut `id`, sebelum menentukan status. Kalau tidak, `payments_one_active_idx` akan menolak perubahan dan webhook gagal terus.
- **Sisa waktu terlalu pendek.** Pembayaran baru ditolak jika pesanan berakhir kurang dari 1 menit lagi.
- **Status tidak dikenal dari provider** dicatat dan diabaikan, tidak pernah dianggap berhasil.

## Kasus uji

| Yang diuji | Jenis | Cara |
| :--- | :--- | :--- |
| Alur sukses | E2E | Pesan → bayar → `confirmed` → tiket muncul |
| Webhook palsu | Integrasi | Tanda tangan salah, timestamp lama, body diubah satu byte: 401 |
| Jumlah berbeda | Integrasi | `review_required`, tidak ada tiket; perintah admin me-refund jumlah yang diterima |
| ID webhook sama, isi berbeda | Integrasi | Diabaikan dan tercatat sebagai error |
| Urutan terbalik | Integrasi | "Gagal" setelah "berhasil": tidak ada perubahan |
| Timeout saat membuat tagihan | Integrasi | fakepay memproses tetapi tidak menjawab: percobaan ulang menghasilkan satu tagihan |
| Belum terselesaikan | Integrasi | Pesan ditahan di DLQ: job mencatat error; setelah diputar ulang, tiket terbit |
| Refund berhenti | Integrasi | Gagal 10 kali, lalu perintah admin melanjutkannya |
| Audit | Integrasi | Setiap perubahan status punya satu transisi beserta ID event provider |
| Webhook ganda | Integrasi | 10 kali bersamaan: satu `payment.succeeded` |
| Event ganda | Integrasi | `payment.succeeded` dua kali: jumlah tiket tetap |
| Bayar terlambat | E2E | Pesanan tetap `expired`, provider menerima tepat satu refund |
| Bayar dua kali | Integrasi | Satu dipakai, satu `refunded` |
| Konfirmasi vs kedaluwarsa | Integrasi | Bersamaan: berakhir `confirmed`, atau `expired` dengan refund |
| Webhook hilang | Integrasi | Rekonsiliasi mengonfirmasi pesanan |
| Refund gagal sementara | Integrasi | Dicoba lagi, provider tetap mencatat satu refund |
| Pesanan orang lain | E2E | Membayar pesanan user lain: 404 |
| Provider simulasi di produksi | Unit | Service menolak start |

## Selesai jika

- [x] Kriteria Milestone 7 di PRD lulus
- [x] Setelah semua test, tidak ada pembayaran `succeeded` yang pesanannya tidak `confirmed`
- [x] Pemeriksaan stok dan pemeriksaan pembayaran yang belum terselesaikan tetap kosong

## Risiko

- **Tahap ini menyangkut uang.** Jalankan `/cybersecurity diff` sebelum merge.
- **Provider asli bisa berperilaku berbeda** dari fakepay, terutama format webhook dan batas waktu refund. Interface kemungkinan perlu disesuaikan saat integrasi.

## Penyimpangan

- **Rekonsiliasi memeriksa semua pembayaran `pending`**, bukan hanya yang lewat batas waktu, dan berjalan tiap 1 menit. Dengan rancangan awal, pesanan sudah kedaluwarsa saat webhook yang hilang ditemukan, sehingga selalu berakhir refund.
- **Pembayaran baru ditandai `expired` setelah provider menutup tagihannya.** Kalau ditandai lebih awal, uang yang masuk belakangan bisa luput jika webhook-nya juga hilang.
- **Kolom `received_currency`** ditambahkan, supaya refund memakai mata uang yang benar-benar diterima.
- **Lock mendahului penyimpanan event webhook**, untuk mencegah deadlock antar-webhook.
- **Pemeriksaan pembayaran** juga melaporkan `review_required` dan refund yang berhenti.
- **Operator di audit** ditulis bersama user sistem operasi, karena nama yang diketik bisa apa saja.
- **Pembayaran untuk pesanan yang tidak dikenal** juga ditolak dan di-refund, bukan dibiarkan.
- **"Pesan ditahan di DLQ"** diuji terpisah: deteksinya di payment-service, pemutaran ulangnya di test Kafka dari Tahap 4.
- **`404` dari provider** hanya dianggap "tagihan tidak ada" jika disertai kode error fakepay, supaya alamat yang salah tidak menutup pembayaran.
