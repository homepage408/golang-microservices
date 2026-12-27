# Rencana Implementasi per Tahap

Rincian kerja dari [09 — Rencana implementasi](../pre-coding/09-rencana-implementasi.md). Rancangan teknisnya tetap di [docs/pre-coding](../pre-coding/README.md); dokumen di sini menjelaskan **urutan mengerjakannya**.

| Tahap | Rencana | Milestone | Ukuran | Status |
| :---: | :--- | :---: | :---: | :--- |
| 0 | [Kerangka repo](2026-12-24-tahap-0-kerangka-repo.md) | – | S | In Progress |
| 1 | [Fondasi dan infrastruktur](2026-12-24-tahap-1-infrastruktur.md) | 1 | M | Completed |
| 2 | [Protobuf dan komunikasi](2026-12-24-tahap-2-grpc-gateway.md) | 2 | M | Completed |
| 3 | [Auth dan user](2026-12-24-tahap-3-auth-user.md) | 3 | L | Completed |
| 4 | [Outbox dan Kafka](2026-12-24-tahap-4-outbox-kafka.md) | 4 | M | Completed |
| 5 | [event-service](2026-12-24-tahap-5-event-service.md) | 5 | M | Draft |
| 6 | [booking-service](2026-12-24-tahap-6-booking-service.md) | 6 | L | Draft |
| 7 | [payment-service](2026-12-24-tahap-7-payment-service.md) | 7 | L | Draft |
| 8 | [notification-service](2026-12-24-tahap-8-notification-service.md) | 8 | S | Draft |
| 9 | [Siap dipakai](2026-12-24-tahap-9-siap-dipakai.md) | Semua | M | Draft |

Ukuran bersifat relatif (S/M/L), bukan perkiraan waktu.

## Cara memakai

1. Muat skill `senior-backend-architect` di awal setiap tahap, lalu baca panduan yang disebut di tabel bawah.
2. Kerjakan berurutan. Setiap tahap mensyaratkan tahap sebelumnya selesai.
3. Setiap langkah bernomor adalah satu commit yang bisa di-build dan lulus test.
4. Satu tahap menjadi satu pull request. Tahap berukuran L boleh dipecah di batas langkah.
5. Ubah status menjadi `In Progress` lalu `Completed`, dan centang checklist seiring pengerjaan.
6. Jika implementasi harus berbeda dari rancangan, perbarui `docs/pre-coding` di commit yang sama.

### Panduan per tahap

`testing-and-verification.md` dan `handover-and-documentation.md` berlaku untuk semua tahap.

| Tahap | Panduan tambahan |
| :---: | :--- |
| 1 | `database-engineering.md`, `security.md` |
| 2 | `architecture-and-design.md`, `security.md` |
| 3 | `security.md`, `database-engineering.md` |
| 4, 8 | `integrations-and-resilience.md` |
| 5 | `database-engineering.md`, `security.md` |
| 6, 7 | `payments-and-critical-ops.md`, `database-engineering.md`, `integrations-and-resilience.md` |
| 9 | `security.md` |

## Laporan akhir tahap

Ditulis di deskripsi pull request:

1. **Perubahan:** 2–5 poin, apa dan kenapa.
2. **File dan komponen** yang dibuat atau diubah.
3. **Pemeriksaan:** perintah yang benar-benar dijalankan beserta hasilnya, dan apa yang **tidak** diuji serta alasannya.
4. **Batasan dan risiko** yang tersisa.
5. **Langkah lanjutan:** migrasi, variabel baru, uji manual.

Penyimpangan dari rencana dicatat di berkas rencana tahap tersebut, di bagian **Penyimpangan**.

## Definisi selesai untuk semua tahap

- [ ] `make lint`, `make test`, dan `make test-integration` lulus, di lokal dan CI
- [ ] Kasus uji pada rencana tahap tersebut sudah ada dan lulus
- [ ] Tidak ada secret di repo, dan tidak ada token atau password di log
- [ ] `.env.example` berisi semua variabel baru
- [ ] Dokumen yang terdampak sudah diperbarui
- [ ] Laporan akhir tahap sudah ditulis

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
