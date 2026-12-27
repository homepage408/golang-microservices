# Tahap 9: Siap Dipakai

- **Tanggal**: 2026-12-24
- **Status**: Draft
- **Prasyarat**: Tahap 8
- **Semua tahap**: [README](README.md)

## 1. Tujuan dan cakupan

Orang lain bisa menjalankan project ini dari nol, dan semua kriteria PRD terbukti lewat test otomatis.

- **Termasuk**: Dockerfile, E2E lengkap, pengukuran target, pemeriksaan keamanan, dokumentasi.
- **Tidak termasuk**: Deployment produksi sungguhan, Kubernetes, OpenTelemetry.

## 2. File

| File | Isi |
| :--- | :--- |
| `build/Dockerfile` | Satu berkas untuk semua service, dengan argumen `SERVICE` |
| `docker-compose.full.yml` | Semua service dalam container, dengan mTLS aktif |
| `test/e2e/` | Skenario per milestone |
| `tools/seed/` | Contoh organizer, event, dan jenis tiket |
| `README.md` | Cara menjalankan |
| `docs/guides/menambah-service.md` | Panduan service baru |
| `docs/guides/operasional.md` | Penanganan DLQ, refund yang berhenti, pembayaran `review_required`, pembayaran belum terselesaikan, selisih stok, rotasi kunci JWT |

## 3. Langkah

- [ ] **1. Image.** Binary statis, user non-root, filesystem read-only, tanpa shell.
- [ ] **2. Compose lengkap.** `ENV=staging` dan mTLS aktif, supaya jalur produksi ikut teruji.
- [ ] **3. E2E.** Satu berkas per milestone PRD, dijalankan di CI terhadap Compose lengkap.
- [ ] **4. Ukur target** di PRD bagian 1.4, catat hasil dan spesifikasi mesinnya.
- [ ] **5. Pemeriksaan keamanan.** Isi [checklist](../pre-coding/06-security.md#13-checklist-sebelum-rilis) dengan bukti, lalu jalankan `/cybersecurity` dan `/QA`.
- [ ] **6. Uji gangguan.** Matikan setiap service dan dependensi satu per satu, cocokkan dengan [tabel dampak](../pre-coding/03-data-flow.md#12-jika-dependensi-mati).
- [ ] **7. Dokumentasi.** Ikuti README di clone baru, lalu perbaiki bagian yang tidak jelas.

## Kasus uji

| Yang diuji | Jenis | Cara |
| :--- | :--- | :--- |
| Semua kriteria PRD | E2E | Milestone 1–8 |
| Target performa | Beban | p95 `/users/me`, refresh, pemesanan, dan penerbitan tiket |
| Gangguan | E2E | Setiap baris tabel dampak |
| Pemanggil tidak sah | E2E | Panggil gRPC langsung tanpa sertifikat: ditolak |
| Image | CI | Berjalan sebagai non-root |

## Selesai jika

- [ ] Clone baru sampai berhasil memesan tiket, hanya dengan mengikuti README
- [ ] Semua kriteria penerimaan PRD hijau di CI
- [ ] Checklist keamanan terisi

## Risiko

- **Lokasi produksi belum ditentukan.** Pengelolaan secret, sertifikat, dan cadangan database baru bisa dirancang setelah itu.
- **Target performa di PRD masih usulan.** Jika tidak tercapai, sepakati dulu apakah target atau rancangannya yang diubah.
