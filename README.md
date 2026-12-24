# golang-microservices

Platform pemesanan tiket event berbasis microservices, dibangun dengan Go, Gin, gRPC, PostgreSQL, Redis, dan Kafka.

> **Status:** Tahap 0, kerangka repo. Belum ada service yang bisa dijalankan.

## Prasyarat

- Go 1.21 atau lebih baru. Versi yang dipakai project (lihat `toolchain` di `go.mod`) diunduh otomatis.
- GNU Make dan Git
- Compiler C (misalnya `gcc`), dibutuhkan race detector saat test

## Perintah

| Perintah | Fungsi |
| :--- | :--- |
| `make help` | Menampilkan semua perintah |
| `make build` | Mengompilasi semua paket |
| `make test` | Menjalankan unit test dengan race detector |
| `make lint` | Memeriksa format, kualitas kode, dan aturan dependensi |
| `make fmt` | Merapikan format kode |
| `make vuln` | Memeriksa kerentanan dependensi |
| `make tidy` | Merapikan `go.mod` |

`make lint` dan `make vuln` mengunduh dan mengompilasi tool-nya saat pertama kali dijalankan, jadi butuh waktu lebih lama.

## Dokumentasi

- [PRD](docs/prd.md)
- [Rancangan teknis](docs/pre-coding/README.md)
- [Rencana per tahap](docs/plan-be/README.md)
