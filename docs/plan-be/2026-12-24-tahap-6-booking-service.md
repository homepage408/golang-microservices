# Tahap 6: booking-service

- **Tanggal**: 2026-12-24
- **Status**: Completed (2026-12-27)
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

- [x] **1. Rangka, migrasi, dan consumer stok.** Semua jenis tiket satu event dimasukkan dalam satu transaksi.
- [x] **2. Ketersediaan.** `GetAvailability` membaca langsung dari DB.
- [x] **3. Membuat pesanan.** Lihat urutan di bawah.
- [x] **4. Melihat pesanan.** Query selalu memuat `user_id`.
- [x] **5. Pembatalan.** Update bersyarat, lalu lepas stok.
- [x] **6. Kedaluwarsa.** Satu pesanan per transaksi, diulang sampai habis, lalu tunggu interval berikutnya.
- [x] **7. Pemeriksaan stok.** Query dari dokumen database sebagai helper test dan job berkala yang mencatat error jika ada selisih.
- [x] **8. Jejak audit.** Fungsi perubahan status di repository selalu menulis `booking_transitions`, sehingga tidak bisa terlewat. Migrasi mencabut hak `UPDATE` dan `DELETE` pada tabel itu.
- [x] **9. Uji beban.** Catat hasilnya di dokumen.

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

- [x] Kriteria Milestone 6 di PRD lulus
- [x] Hasil uji beban tercatat, dan sudah diputuskan apakah antrean virtual diperlukan

## Risiko

- **Semua pembeli mengantre di satu baris stok.** Jaga transaksi tetap pendek: tidak ada panggilan jaringan di dalamnya.
- **Test bersamaan bisa lolos karena kebetulan.** Jalankan berulang di CI, misalnya `-count=5`.

## Penyimpangan

- **Request yang pasti gagal ditolak lebih awal.** Saat membaca harga, sisa stok ikut dibaca, sehingga pembeli yang terlambat tidak ikut mengantre di lock. Penentu akhirnya tetap update bersyarat.
- **Semua kegagalan memeriksa key sekali lagi**, bukan hanya pelanggaran `bookings_one_pending_idx`. Request ulang juga bisa kalah karena request pertama mengambil tiket terakhir.
- **Stok, item, dan audit dikirim dalam satu batch** supaya lock stok dipegang sesingkat mungkin.
- **Satu pesanan yang rusak tidak menghentikan kedaluwarsa.** Pesanan itu dilewati dan dicatat sebagai error, lalu dicoba lagi pada putaran berikutnya.
- **`GetPayableBooking` sudah dibuat** karena bagian dari kontrak; pemakainya baru ada di Tahap 7.
- **Use case ada di `bookings.go`**, dan job memakai `pkg/jobs`, jadi folder `delivery/job` tidak dibuat.
- **Pemeriksaan stok** berjalan tiap 5 menit dan membaca seluruh pesanan. Kalau tabelnya sudah besar, batasi ke event yang masih dijual.
