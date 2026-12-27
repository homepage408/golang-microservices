# 08 — Observability dan Testing

## 1. Logging

JSON lewat `slog`. Field wajib: `time`, `level`, `msg`, `service`, `env`, `request_id`. Untuk request ditambah `method` atau `rpc`, `status`, dan `duration_ms`.

- Gateway membuat `request_id`. Nilai `X-Request-ID` dari client hanya dipakai jika formatnya valid (maksimal 64 karakter, huruf/angka/`-`/`_`), supaya tidak bisa menyisipkan isi palsu ke log.
- ID diteruskan lewat metadata gRPC, disimpan di outbox, lalu masuk ke header Kafka. Satu ID cukup untuk menelusuri satu langkah sampai semua efeknya. Pemesanan dan webhook adalah request berbeda, jadi log keduanya dihubungkan lewat `booking_id` dan `payment_id`.
- `x-request-id` cukup untuk MVP. OpenTelemetry menyusul di fase berikutnya.

## 2. Interceptor gRPC

Urutan di server: request ID → logging dan latensi → recovery → identitas pemanggil. Recovery ada di dalam logging supaya request yang panic tetap punya baris log lengkap dengan `request_id`. Middleware gateway mengikuti urutan yang sama.

Detail error hanya ditulis di log service yang mengalaminya; pemanggil hanya menerima kode dan pesan umum.

## 3. Health check

| Endpoint | Memeriksa |
| :--- | :--- |
| `GET /healthz` | Proses hidup saja, tanpa dependensi |
| `GET /readyz` | Tidak sedang shutdown, dan minimal satu service tujuan sehat. Status tiap service ikut ditampilkan. |
| gRPC Health | Database milik service tersebut |

Jika hanya satu service yang mati, gateway tetap *ready* supaya endpoint milik service lain tetap bisa dipakai.

Redis dan Kafka mati tidak membuat service *not ready*, karena keduanya punya jalur cadangan. Statusnya dicatat di log.

## 4. Metrik (fase berikutnya)

Latensi dan error per route/RPC, pemakaian pool DB, umur event tertua di outbox, consumer lag, jumlah pesan DLQ, dan jumlah kejadian reuse.

Metrik bisnis: pesanan dibuat, dikonfirmasi, dan kedaluwarsa; waktu dari pembayaran sampai konfirmasi; jumlah refund; pembayaran `review_required`; [pembayaran yang belum terselesaikan](04-database.md#124-webhook-pembayaran); hasil [pemeriksaan stok](04-database.md#125-pemeriksaan-stok).

## 5. Strategi testing

| Lapisan | Alat | Cakupan |
| :--- | :--- | :--- |
| Unit | `testing` + fake buatan sendiri | Usecase, JWT, validasi, pemetaan error |
| Integrasi | `testcontainers-go` | Repository, transaksi, Redis, Kafka |
| Kontrak | `buf lint`, `buf breaking` | File proto |
| E2E | Program asli, container PostgreSQL dan Redis, HTTP client | Kriteria penerimaan PRD |

Semua test dijalankan dengan `-race`.

## 6. Kasus uji wajib

| Area | Kasus |
| :--- | :--- |
| Rotasi | Token lama menjadi revoked, `replaced_by` terisi, family sama |
| Reuse | Token lama dipakai lagi: seluruh family dicabut, **dan perubahan benar-benar tersimpan di DB** |
| Bersamaan | 20 refresh paralel dengan token sama: maksimal satu berhasil, dan akhirnya tidak ada token aktif di family |
| Umur sesi | Rotasi tidak pernah melewati `family_expires_at` |
| Cookie | Atribut benar, dan browser client mengirimnya ke `/refresh` **dan** `/logout` |
| Logout | Token dicabut, cookie dihapus, aman dipanggil dua kali |
| JWT | Ditolak: kedaluwarsa, tanda tangan salah, `alg: none`, HS256, `aud`/`iss`/`kid` salah |
| Header palsu | `x-user-id` dari client tidak pernah sampai ke service |
| CSRF | Origin asing ke `/refresh` dan `/logout` mendapat 403 |
| Register | Dua register bersamaan dengan email sama (beda huruf besar): satu sukses, satu 409 |
| Outbox | Kafka mati saat register: tetap 201, event terkirim setelah Kafka pulih |
| Consumer | Event ganda tidak membuat profil ganda; payload rusak masuk DLQ; DB mati tidak mengisi DLQ |
| Profil | `/users/me` berhasil walau event belum diproses |
| Rate limit | 429 dengan `Retry-After`; tetap membatasi saat Redis mati |
| **Rebutan stok** | 200 pemesanan bersamaan untuk stok 50: tepat 50 berhasil, stok tidak pernah minus |
| Idempotensi | Request sama dikirim 10 kali bersamaan: satu pesanan. Key sama dengan isi beda: 409 |
| Gagal sebagian | Dua jenis tiket, salah satunya habis: tidak ada stok yang tertahan |
| Konfirmasi vs kedaluwarsa | Dijalankan bersamaan: hanya satu yang menang, stok tetap cocok |
| Kedaluwarsa | Stok kembali dan bisa dipesan lagi; aman dengan beberapa replika |
| Bayar terlambat | Pesanan tetap `expired`, dana di-refund tepat satu kali |
| Bayar dua kali | Satu pembayaran dipakai, satu di-refund |
| Webhook | Ditolak: tanda tangan salah, timestamp lama, jumlah berbeda. Webhook ganda tidak berefek |
| Webhook hilang | Rekonsiliasi tetap mengonfirmasi pesanan |
| Kepemilikan | Pesanan dan event milik orang lain selalu 404 |
| Harga | Field harga dari client ditolak |
| Notifikasi | Event ganda menghasilkan satu baris; SMTP mati lalu pulih, email tetap terkirim |
| Shutdown | Request dan pesan yang sedang berjalan selesai saat `SIGTERM` |

| Audit | Setiap perubahan status punya satu baris transisi; role aplikasi tidak bisa mengubah atau menghapusnya |
| Jumlah tidak cocok | `review_required`, tidak ada tiket, admin bisa me-refund |
| Belum terselesaikan | Tahan `payment.succeeded` di DLQ: job mencatat error, dan hilang setelah pesan diputar ulang |

### Aturan menulis test

- **Waktu:** batas waktu bisnis dihitung dengan `now()` milik database, supaya semua replika memakai jam yang sama. Test mengatur kolom seperti `expires_at` ke masa lalu, bukan memalsukan jam. Jam palsu hanya untuk logika di Go, misalnya masa berlaku JWT.
- **Tanpa `sleep` tetap:** tunggu kondisi dengan batas waktu.
- **Setiap route terproteksi** diuji tanpa token (401), dengan role yang salah (403), dan dengan data milik orang lain (404).
- **Nilai batas** ikut diuji: 0, negatif, daftar kosong, `limit` melebihi maksimal.
- **Migrasi kedua dan seterusnya** diuji pada database yang sudah berisi data.
- **Database tidak di-mock.** Yang dipalsukan hanya pihak luar, seperti provider pembayaran.

Setelah setiap test yang menyentuh stok, query pemeriksaan stok harus kosong.

## 7. Uji beban

Dilakukan setelah alur pemesanan selesai: banyak pembeli memperebutkan satu kategori tiket. Yang diukur adalah pemesanan per detik, p95, dan pemakaian pool. Hasilnya menentukan apakah antrean virtual diperlukan. Jalankan dengan `make load`.

**Hasil 2026-12-27** di satu laptop (8 inti, PostgreSQL di container), lewat gRPC tanpa gateway: 10.000 pembeli, 5.000 tiket dari satu kategori, 200 request bersamaan.

| Pool | Pesanan/detik | p50 | p95 | p99 | Ditolak karena habis, p95 | Menunggu lock |
| :---: | :---: | :---: | :---: | :---: | :---: | :---: |
| 10 | 282 | 682 ms | 840 ms | 903 ms | 145 ms | 6,7 dari 10 |
| 25 | 245 | 763 ms | 1.044 ms | 1.226 ms | 329 ms | 18,9 dari 25 |

- Stok tidak pernah terlampaui dan tidak ada request yang gagal karena sebab lain.
- Pembatasnya adalah lock pada satu baris stok, jadi **menambah koneksi tidak mempercepat**. Default 10 dipertahankan.
- **Keputusan: antrean virtual belum diperlukan.** Dengan sekitar 280 pesanan per detik, 5.000 tiket habis dalam 18 detik.
- Batas yang perlu diingat: waktu tunggu tumbuh sebanding dengan jumlah request bersamaan. Pada kecepatan ini, sekitar 1.400 request yang menunggu sekaligus untuk satu kategori sudah menyentuh batas 5 detik dan mendapat `504`. Ini perhitungan, bukan hasil uji. Tinjau lagi jika penjualan sebesar itu diharapkan, dan ukur ulang di server produksi.

## 8. Pipeline CI

Lint → cek hasil generate tidak berubah → unit test → build → integrasi → `govulncheck` dan pemindaian secret → E2E.
