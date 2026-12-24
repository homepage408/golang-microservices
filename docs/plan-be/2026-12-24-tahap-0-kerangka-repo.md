# Tahap 0: Kerangka Repo

- **Tanggal**: 2026-12-24
- **Status**: In Progress (menunggu CI hijau di GitHub)
- **Prasyarat**: Tidak ada
- **Semua tahap**: [README](README.md)

## 1. Tujuan dan cakupan

Repo bisa di-build, di-lint, dan diuji dengan perintah yang sama di semua mesin dan di CI, sebelum ada logika apa pun.

- **Termasuk**: Go module, Makefile, lint, CI, `.env.example`.
- **Tidak termasuk**: Docker Compose, kode service.

## 2. File

| File | Isi |
| :--- | :--- |
| `go.mod` | Module `github.com/homepage408/golang-microservices`, `go 1.27.0`, `toolchain go1.27.5` |
| `Makefile` | `help`, `build`, `test`, `lint`, `vuln`, `tidy` |
| `.golangci.yml` | Aturan lint |
| `.env.example` | Variabel bersama saja, tanpa nilai rahasia |
| `.gitignore` | Tambah `bin/`, `secrets/`, `coverage/` |
| `.github/workflows/ci.yml` | Pipeline |
| `pkg/buildinfo/` | Versi dan commit; paket pertama agar build dan test punya isi |

## 3. Langkah

- [x] **1. Module.** Buat `go.mod`, `pkg/buildinfo` beserta test-nya. Pastikan `go version` di dalam repo menampilkan 1.27.x; Go 1.25 di mesin ini akan mengunduhnya otomatis.
- [x] **2. Makefile.** Versi tool dikunci sebagai variabel di satu tempat dan dijalankan dengan `go run <paket>@<versi>`, supaya dependensi tool tidak masuk `go.mod` aplikasi.
- [x] **3. Lint.** Aktifkan `errcheck`, `govet`, `staticcheck`, `gosec`, `bodyclose`, `contextcheck`, `errorlint`, `depguard`.
- [x] **4. CI.** Jalankan lint, test dengan `-race`, build, dan `govulncheck` pada setiap pull request. Action pihak ketiga dikunci ke commit SHA, dan izin token hanya baca.
- [x] **5. README.** Prasyarat dan daftar perintah.

## 4. Aturan `depguard`

| Lokasi | Dilarang mengimpor |
| :--- | :--- |
| `**/internal/domain/**` | Gin, gRPC, pgx, go-redis, sarama, `gen/` |
| `**/internal/usecase/**` | Gin, gRPC, pgx, go-redis, sarama |
| `pkg/**` | `services/**` |

## Kasus uji

| Yang diuji | Jenis | Cara |
| :--- | :--- | :--- |
| Aturan dependensi bekerja | Manual | Impor pgx sementara di folder `domain`, lint harus gagal |
| CI menahan kesalahan | Manual | Pull request percobaan dengan test gagal harus merah |

## Selesai jika

- [ ] Clone baru, lalu `make lint test build` lulus tanpa langkah tambahan
- [ ] CI hijau di GitHub

## Risiko

- **Unduhan pertama lambat** karena toolchain dan tool diambil saat pertama kali dijalankan. Di CI, aktifkan cache Go.
