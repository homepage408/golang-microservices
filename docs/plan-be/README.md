# Rencana Implementasi per Tahap

Rincian kerja dari [09 — Rencana implementasi](../pre-coding/09-rencana-implementasi.md). Rancangan teknisnya tetap di [docs/pre-coding](../pre-coding/README.md); dokumen di sini menjelaskan **urutan mengerjakannya**.

| Tahap | Rencana | Milestone | Ukuran | Status |
| :---: | :--- | :---: | :---: | :--- |
| 0 | [Kerangka repo](2026-12-24-tahap-0-kerangka-repo.md) | – | S | In Progress |
| 1 | [Fondasi dan infrastruktur](2026-12-24-tahap-1-infrastruktur.md) | 1 | M | Draft |
| 2 | [Protobuf dan komunikasi](2026-12-24-tahap-2-grpc-gateway.md) | 2 | M | Draft |
| 3 | [Auth dan user](2026-12-24-tahap-3-auth-user.md) | 3 | L | Draft |
| 4 | [Outbox dan Kafka](2026-12-24-tahap-4-outbox-kafka.md) | 4 | M | Draft |
| 5 | [event-service](2026-12-24-tahap-5-event-service.md) | 5 | M | Draft |
| 6 | [booking-service](2026-12-24-tahap-6-booking-service.md) | 6 | L | Draft |
| 7 | [payment-service](2026-12-24-tahap-7-payment-service.md) | 7 | L | Draft |
| 8 | [notification-service](2026-12-24-tahap-8-notification-service.md) | 8 | S | Draft |
| 9 | [Siap dipakai](2026-12-24-tahap-9-siap-dipakai.md) | Semua | M | Draft |

Ukuran bersifat relatif (S/M/L), bukan perkiraan waktu.

## Cara memakai

1. Kerjakan berurutan. Setiap tahap mensyaratkan tahap sebelumnya selesai.
2. Setiap langkah bernomor adalah satu commit yang bisa di-build dan lulus test.
3. Satu tahap menjadi satu pull request. Tahap berukuran L boleh dipecah di batas langkah.
4. Ubah status menjadi `In Progress` lalu `Completed`, dan centang checklist seiring pengerjaan.
5. Jika implementasi harus berbeda dari rancangan, perbarui `docs/pre-coding` di commit yang sama.

## Definisi selesai untuk semua tahap

- [ ] `make lint`, `make test`, dan `make test-integration` lulus, di lokal dan CI
- [ ] Kasus uji pada rencana tahap tersebut sudah ada dan lulus
- [ ] Tidak ada secret di repo, dan tidak ada token atau password di log
- [ ] `.env.example` berisi semua variabel baru
- [ ] Dokumen yang terdampak sudah diperbarui

## Keputusan yang harus pasti

| Keputusan | Paling lambat | Default |
| :--- | :--- | :--- |
| Refresh ganda ditangani client atau server | Sebelum Tahap 3 | Client |
| Frontend dan API satu *site* | Sebelum Tahap 3 | Ya |
| Organizer diangkat lewat perintah admin | Sebelum Tahap 3 | Ya |
| **Kuota per kategori atau nomor kursi** | **Sebelum Tahap 5** | Kuota per kategori |
| Lama stok ditahan dan batas tiket | Sebelum Tahap 6 | 10 menit, 4 tiket |
| Lokasi produksi | Sebelum Tahap 9 | Belum ada |

Jika nomor kursi yang dipilih, rencana Tahap 5 dan 6 harus ditulis ulang.
