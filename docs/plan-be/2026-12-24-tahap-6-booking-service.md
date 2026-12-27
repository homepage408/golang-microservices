# Tahap 6: booking-service

- **Tanggal**: 2026-12-24
- **Status**: Draft
- **Prasyarat**: Tahap 5
- **Semua tahap**: [README](README.md)

## 1. Tujuan dan cakupan

User bisa memesan tiket tanpa pernah melebihi stok, dan pesanan yang tidak dibayar melepas stoknya sendiri.

- **Termasuk**: Stok, pesanan, pembatalan, kedaluwarsa, uji rebutan stok.
- **Tidak termasuk**: Konfirmasi dan penerbitan tiket (Tahap 7), email (Tahap 8).

Rancangan: [04 §9 dan §12](../pre-coding/04-database.md#12-transaksi-tiket), [03 §7–9](../pre-coding/03-data-flow.md).

## 2. File

| File | Isi |
| :--- | :--- |
| `proto/booking/v1/` | Kontrak |
| `booking-service/internal/domain/booking.go` | Status dan transisi yang sah |
| `booking-service/internal/usecase/` | `create.go`, `cancel.go`, `expire.go`, `query.go`, `inventory.go` |
| `booking-service/internal/delivery/consumer/` | `event.published` |
| `booking-service/internal/delivery/job/` | Kedaluwarsa |
| `gateway/internal/delivery/http/booking.go` | Route pesanan dan ketersediaan |
| `test/load/` | Uji beban |

## 3. Langkah

- [ ] **1. Rangka, migrasi, dan consumer stok.** Semua jenis tiket satu event dimasukkan dalam satu transaksi.
- [ ] **2. Ketersediaan.** `GetAvailability` membaca langsung dari DB.
- [ ] **3. Membuat pesanan.** Lihat urutan di bawah.
- [ ] **4. Melihat pesanan.** Query selalu memuat `user_id`.
- [ ] **5. Pembatalan.** Update bersyarat, lalu lepas stok.
- [ ] **6. Kedaluwarsa.** Satu pesanan per transaksi, diulang sampai habis, lalu tunggu interval berikutnya.
- [ ] **7. Pemeriksaan stok.** Query dari dokumen database sebagai helper test dan job berkala yang mencatat error jika ada selisih.
- [ ] **8. Jejak audit.** Fungsi perubahan status di repository selalu menulis `booking_transitions`, sehingga tidak bisa terlewat. Migrasi mencabut hak `UPDATE` dan `DELETE` pada tabel itu.
- [ ] **9. Uji beban.** Catat hasilnya di dokumen.

## 4. Urutan membuat pesanan

1. Validasi: 1–4 tiket secara total, tanpa jenis berulang.
2. Hitung `request_hash` dari `event_id` dan item yang sudah diurutkan.
3. Buka transaksi, baca harga, hitung total.
4. `INSERT bookings ... ON CONFLICT ON CONSTRAINT bookings_idempotency_key DO NOTHING`.
5. Jika tidak ada baris masuk, berarti request ulang: ambil pesanan lama dan bandingkan `request_hash`.
6. Tahan stok per item, terurut menurut `ticket_type_id`.
7. `INSERT booking_items`, lalu commit.

> **Request ulang yang datang bersamaan.** `ON CONFLICT` saja tidak cukup. Dalam pengujian di PostgreSQL 18 dengan 20 request identik yang bersamaan sebanyak 25 ronde, 16 dari 500 request gagal di `bookings_one_pending_idx`, bukan di constraint idempotensi. Tidak ada pesanan ganda, tetapi client menerima error yang salah.
>
> Karena itu, pelanggaran `bookings_one_pending_idx` ditangani begini: rollback, cari pesanan dengan `(user_id, idempotency_key)`, kembalikan jika ada, dan baru balas `409 PENDING_BOOKING_EXISTS` jika tidak ada.

## Kasus uji

| Yang diuji | Jenis | Cara |
| :--- | :--- | :--- |
| **Rebutan stok** | Integrasi | 200 user berbeda bersamaan, stok 50: tepat 50 sukses, 150 mendapat `TICKETS_UNAVAILABLE` |
| Request ulang bersamaan | Integrasi | 20 request identik, 25 ronde: satu pesanan per ronde, **semua** response sukses dengan ID yang sama |
| Key sama, isi berbeda | Integrasi | 409 `IDEMPOTENCY_KEY_REUSED` |
| Gagal sebagian | Integrasi | Item kedua habis: stok item pertama tidak berubah |
| Deadlock | Integrasi | Dua user memesan jenis A dan B dengan urutan terbalik, berulang kali: tidak ada deadlock |
| Batal vs kedaluwarsa | Integrasi | Bersamaan: stok dilepas tepat sekali |
| Kedaluwarsa dengan dua replika | Integrasi | Tidak ada yang diproses dua kali |
| Audit | Integrasi | Buat, batal, dan kedaluwarsa masing-masing menulis satu transisi; `UPDATE` oleh role aplikasi ditolak |
| Nilai batas | Unit | Jumlah 0, negatif, 5, daftar kosong, jenis berulang: ditolak |
| Kepemilikan | E2E | Lihat dan batalkan pesanan orang lain: 404 |
| Harga dari client | E2E | Field `price` ditolak dengan 400 |
| Stok cocok | Integrasi | Pemeriksaan stok kosong setelah **setiap** test di atas |

## Selesai jika

- [ ] Kriteria Milestone 6 di PRD lulus
- [ ] Hasil uji beban tercatat, dan sudah diputuskan apakah antrean virtual diperlukan

## Risiko

- **Semua pembeli mengantre di satu baris stok.** Jaga transaksi tetap pendek: tidak ada panggilan jaringan di dalamnya.
- **Test bersamaan bisa lolos karena kebetulan.** Jalankan berulang di CI, misalnya `-count=5`.
