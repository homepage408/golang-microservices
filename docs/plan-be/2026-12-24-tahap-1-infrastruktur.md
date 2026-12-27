# Tahap 1: Fondasi dan Infrastruktur

- **Tanggal**: 2026-12-24
- **Status**: Completed (CI belum terbukti)
- **Prasyarat**: Tahap 0
- **Semua tahap**: [README](README.md)

## 1. Tujuan dan cakupan

Dependensi lokal menyala dengan satu perintah, dan service bisa terhubung lalu menutup koneksinya dengan rapi.

- **Termasuk**: Compose, database dan role, migrasi `auth_db` dan `user_db`, paket dasar di `pkg/`.
- **Tidak termasuk**: gRPC, HTTP, logika bisnis.

Rancangan: [07 — Infrastruktur](../pre-coding/07-infrastruktur.md), [04 — Database](../pre-coding/04-database.md).

## 2. File

| File | Isi |
| :--- | :--- |
| `docker-compose.yml` | PostgreSQL, Redis, Kafka, `kafka-init`, Mailpit |
| `deploy/postgres/init.sh` | Membuat enam database dan role `*_migrator` serta `*_app` |
| `deploy/kafka/topics.sh` | Membuat topik dan DLQ |
| `pkg/config/` | Membaca env ke struct, gagal dengan daftar semua variabel yang salah |
| `pkg/logger/` | `slog` JSON dengan redaksi |
| `pkg/lifecycle/` | Menjalankan komponen dan menutupnya dalam urutan terbalik |
| `pkg/postgres/`, `pkg/redisx/` | Membuat pool dan client dari config |
| `pkg/testkit/` | Container PostgreSQL, Redis, dan Kafka untuk test integrasi |
| `services/{auth,user}-service/` | `cmd/main.go`, `internal/config`, `internal/container`, `migrations/` |

## 3. Langkah

- [x] **1. Compose.** Semua port di `127.0.0.1`, semua image memakai versi tetap, semua container punya healthcheck.
- [x] **2. Database dan role.** Role `*_app` mendapat hak lewat `ALTER DEFAULT PRIVILEGES`, sehingga tabel dari migrasi berikutnya otomatis bisa diakses tanpa hak mengubah skema.
- [x] **3. Config dan logger.** Tipe `Secret` mencetak `[REDACTED]` lewat `String()` dan `LogValue()`, jadi secret aman walau seluruh config tercetak.
- [x] **4. Lifecycle.** Satu context untuk seluruh proses, batas shutdown 20 detik, sinyal kedua memaksa keluar.
- [x] **5. Koneksi.** Ping saat start dengan batas waktu. PostgreSQL wajib hidup; Redis dan Kafka boleh menyusul dan hanya menghasilkan peringatan.
- [x] **6. Migrasi.** `make migrate-up`, `migrate-down`, dan `migrate-new` dengan parameter `SERVICE=`. Skema awal disalin dari dokumen database.
- [x] **7. Rangka dua service.** Terhubung, menulis log siap, menunggu sinyal, lalu menutup semuanya.

## 4. Catatan

- `make down` tidak menghapus volume. Menghapus data memakai perintah terpisah, `make reset`, yang meminta konfirmasi.

## Kasus uji

| Yang diuji | Jenis | Cara |
| :--- | :--- | :--- |
| Config tidak lengkap | Unit | Semua variabel yang salah disebut dalam satu error |
| Secret tidak bocor | Unit | Cetak config dengan `%v`, `%+v`, dan `slog` |
| Urutan shutdown | Unit | Komponen palsu mencatat urutan tutup, termasuk saat salah satunya error |
| Migrasi | Integrasi | `up` → `down` → `up` pada database kosong |
| Hak akses role | Integrasi | `*_app` bisa `INSERT`, tetapi `CREATE TABLE` ditolak |
| Isolasi database | Integrasi | Role auth tidak bisa terhubung ke `user_db` |

## Selesai jika

- [x] `make up` membuat semua healthcheck hijau
- [x] Kedua service menyala dan berhenti bersih saat `SIGTERM`, tanpa koneksi tersisa di `pg_stat_activity`

## Risiko

- **Listener Kafka ganda** sering salah konfigurasi. Uji akses dari host dan dari container lain.
- **Script init hanya berjalan pada volume kosong.** Perubahan role setelahnya butuh `make reset` atau perintah manual.

## Penyimpangan

| Rencana | Yang dibuat | Alasan |
| :--- | :--- | :--- |
| `deploy/kafka/topics.sh` dan `kafka-init` | `tools/topics` (Go) | Script menyalakan JVM per topik dan butuh lebih dari satu menit; versi Go selesai dalam hitungan detik |
| CLI `golang-migrate` dengan build tag | `tools/migrate`, memakai library-nya | Password tidak muncul di argumen proses, dan memakai config yang sama dengan service |
| Port bawaan | Port 15432, 16379, 19092 | Port bawaan sering sudah dipakai project lain |
| PostgreSQL dan Redis selalu di container | Bisa memakai server yang sudah ada | Menghemat RAM di komputer yang sudah menjalankan keduanya |
| Container Redis dan Kafka di `testkit` | Baru PostgreSQL | Belum ada test yang memakainya; ditambahkan di Tahap 3 dan 4 |
