# Tahap 5: event-service

- **Tanggal**: 2026-12-24
- **Status**: Completed (2026-12-27)
- **Prasyarat**: Tahap 4, dan keputusan **kuota per kategori** (disetujui 2026-12-27)
- **Semua tahap**: [README](README.md)

## 1. Tujuan dan cakupan

Organizer bisa membuat dan mempublikasikan event dengan jenis tiketnya, dan publik bisa menemukannya.

- **Termasuk**: Seluruh `EventService`, cache detail, event `event.published`.
- **Tidak termasuk**: Sisa stok (Tahap 6), pembatalan event, gambar.

Rancangan: [04 §8](../pre-coding/04-database.md#8-skema-event_db), [05 §1.4](../pre-coding/05-api-contract.md#14-tiket-request-dan-response).

## 2. File

| File | Isi |
| :--- | :--- |
| `proto/event/v1/`, `proto/events/v1/ticketing_events.proto` | Kontrak. Dari berkas event Kafka, baru `EventPublished` yang dipakai |
| `services/event-service/` | Struktur lengkap, migrasi, ditambah outbox |
| `event-service/internal/domain/event.go` | Aturan draft, publikasi, dan jadwal |
| `event-service/internal/repository/` | Query, pencarian, cursor |
| `gateway/internal/delivery/http/event.go`, `organizer.go` | Route publik dan organizer |

## 3. Langkah

- [x] **1. Rangka service dan migrasi.**
- [x] **2. Draft.** Buat, ubah, dan daftar milik sendiri. Setiap query memuat `organizer_id`.
- [x] **3. Jenis tiket.** `PUT` mengganti seluruh daftar dalam satu transaksi, setelah me-lock baris event agar tidak bertabrakan dengan publikasi.
- [x] **4. Publikasi.** `UPDATE ... WHERE status = 'draft'` lalu tulis outbox, dalam satu transaksi.
- [x] **5. Daftar dan pencarian publik.** Hanya event yang sudah dipublikasikan dan belum selesai.
- [x] **6. Cache detail.** Hanya event yang sudah dipublikasikan. Draft tidak pernah masuk cache.
- [x] **7. Route gateway**, rate limit, dan pemeriksaan role.

## 4. Aturan

| Aturan | Nilai |
| :--- | :--- |
| Syarat publikasi | Minimal satu jenis tiket, `starts_at` di masa depan, semua masa penjualan berakhir paling lambat saat event mulai |
| Jenis tiket per event | Maksimal 10 |
| Urutan daftar | `starts_at`, lalu `id` |
| Cursor | Kedua nilai di atas, di-encode Base64URL; cursor rusak mendapat 400 |
| Draft orang lain atau diakses publik | 404 |

Kata kunci pencarian diproses dengan `websearch_to_tsquery('simple', $1)`, yang aman terhadap masukan bebas.

## Kasus uji

| Yang diuji | Jenis | Cara |
| :--- | :--- | :--- |
| Kepemilikan | Integrasi | Organizer B mengubah event A: 404 |
| Role | E2E | User biasa di route organizer: 403 |
| Ubah setelah publikasi | Integrasi | 409 `EVENT_NOT_EDITABLE` |
| Publikasi bersamaan | Integrasi | 10 kali bersamaan: satu event Kafka |
| Publikasi vs ganti jenis tiket | Integrasi | Isi `event.published` selalu sama dengan isi database |
| Draft tersembunyi | E2E | Tidak muncul di daftar, detail, maupun cache |
| Cursor | Integrasi | Telusuri semua halaman saat banyak event berwaktu sama: tidak ada yang ganda atau hilang |
| Pencarian | Integrasi | Karakter khusus tidak menyebabkan error |

## Selesai jika

- [x] Kriteria Milestone 5 di PRD lulus lewat E2E
- [x] `event.published` terlihat di Kafka dengan isi lengkap

## Risiko

- **Harga dan kuota terkunci setelah publikasi.** Salah ketik berarti harus membuat event baru, jadi pesan di API perlu menjelaskannya.
- **Pencarian tanpa stemming.** Konfigurasi `simple` hanya mencocokkan kata utuh, jadi "konser" tidak menemukan "konserku".

## Penyimpangan

- **Batas harga 1 miliar rupiah per tiket** ditambahkan agar salah ketik tidak lolos dan total pesanan tidak mungkin melewati batas angka.
- **Masa penjualan yang sudah lewat** juga menolak publikasi, karena tiketnya tidak akan pernah bisa dijual.
- **Cache tidak perlu dihapus**, karena event yang sudah dipublikasikan tidak pernah berubah. Jika nanti ada pembatalan event, cache harus dihapus saat itu.
- **Cursor tidak ditandatangani.** Isinya hanya posisi, dan pemeriksaan pemilik tetap ada di query.
- **E2E** ada di `test/e2e/organizer_test.go`.
