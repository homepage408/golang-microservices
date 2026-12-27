# Tahap 2: Protobuf dan Komunikasi

- **Tanggal**: 2026-12-24
- **Status**: Completed (CI belum terbukti)
- **Prasyarat**: Tahap 1
- **Semua tahap**: [README](README.md)

## 1. Tujuan dan cakupan

Request REST masuk ke gateway, diteruskan lewat gRPC, dan bisa ditelusuri dengan satu `request_id`.

- **Termasuk**: Proto auth dan user, `pkg/grpcx`, `pkg/apperror`, kerangka gateway.
- **Tidak termasuk**: Logika auth yang sebenarnya; handler gRPC masih membalas `UNIMPLEMENTED`.

Rancangan: [05 — Kontrak API](../pre-coding/05-api-contract.md), [06 — Security](../pre-coding/06-security.md#1-batas-kepercayaan).

## 2. File

| File | Isi |
| :--- | :--- |
| `buf.yaml`, `buf.gen.yaml` | Lint `STANDARD`, breaking check, plugin Go |
| `proto/auth/v1`, `proto/user/v1`, `gen/` | Kontrak dan hasil generate |
| `pkg/apperror/` | Tipe error dengan kode, dan pemetaan ke gRPC serta HTTP |
| `pkg/grpcx/server.go`, `client.go` | Pembuatan server dan client dengan nilai aman |
| `pkg/grpcx/interceptor/` | Recovery, request ID, logging, identitas pemanggil |
| `services/gateway/internal/delivery/http/` | Router, middleware, format response |
| `services/gateway/internal/client/` | Client gRPC per service |
| `deploy/certs/` | Script `make certs` untuk sertifikat lokal; hasilnya masuk `secrets/` |

## 3. Langkah

- [x] **1. Proto.** `make proto` menjalankan lint lalu generate. CI gagal jika `gen/` berbeda dari hasil generate.
- [x] **2. Error.** Satu tabel pemetaan kode domain ↔ gRPC ↔ HTTP. Kode dikirim lewat `ErrorInfo.reason`. Error yang tidak dikenal selalu menjadi `INTERNAL`.
- [x] **3. Interceptor.** Urutan: recovery → request ID → logging → identitas pemanggil. Buat versi unary saja, karena tidak ada RPC streaming.
- [x] **4. mTLS dan allowlist.** Pemanggil dikenali dari SAN sertifikat. RPC yang tidak ada di allowlist ditolak. Mode tanpa TLS hanya diterima saat `ENV=local`.
- [x] **5. Client gRPC.** Timeout per RPC dari tabel di dokumen kontrak. Retry hanya untuk RPC yang terdaftar sebagai operasi baca.
- [x] **6. Kerangka gateway.** Timeout HTTP, batas body 1 MiB, `SetTrustedProxies`, format error, `404`/`405` dalam format yang sama.
- [x] **7. Health check.** gRPC Health di setiap service, `/healthz` dan `/readyz` di gateway.

## 4. Urutan middleware gateway

Request ID → logging → recovery → batas body → CORS → rate limit → auth → handler. Rate limit dan auth baru diisi di Tahap 3.

## Kasus uji

| Yang diuji | Jenis | Cara |
| :--- | :--- | :--- |
| Pemetaan error | Unit | Setiap kode punya pasangan gRPC dan HTTP; tidak ada yang terlewat |
| Error internal tidak bocor | Unit | Pesan error SQL tidak muncul di response |
| Panic | Unit | Satu request mendapat 500, server tetap hidup |
| Header palsu | Integrasi | `x-user-id` dari client tidak sampai ke service |
| Request ID | Integrasi | ID yang sama ada di log gateway dan service; nilai tidak valid diganti |
| Allowlist | Integrasi | Sertifikat user-service memanggil `Login`: ditolak |
| Tanpa TLS di luar lokal | Unit | Service menolak start |
| Refresh tidak di-retry | Unit | Server palsu membalas `UNAVAILABLE`, jumlah panggilan tetap satu |

## Selesai jika

- [x] `POST /api/v1/auth/login` sampai ke auth-service dan kembali sebagai error dalam format standar
- [x] Mematikan satu service membuat endpoint-nya `503`, sedangkan `/readyz` gateway tetap `200`

## Risiko

- **Retry bawaan gRPC** bisa mengirim ulang tanpa disadari. Konfigurasi service harus eksplisit, dan test `Refresh` di atas menjaganya.

## Penyimpangan

| Rencana | Yang dibuat | Alasan |
| :--- | :--- | :--- |
| Recovery paling luar | Request ID → logging → recovery | Request yang panic tetap tercatat dengan `request_id` |
| `pkg/grpcx/interceptor/` | Satu paket `pkg/grpcx` | Interceptor, server, dan client berbagi tipe yang sama |
| `deploy/certs/` | `scripts/gen-certs.sh` | Sama dengan script lokal lainnya |
| Semua route auth | Hanya `POST /auth/login` | Route lain butuh cookie dan JWT dari Tahap 3; route login pun belum memasang cookie |
| Test header palsu dan allowlist di `test/integration` | Di paket masing-masing, lewat koneksi sungguhan | Tidak butuh Docker, jadi ikut `make test` |

`buf breaking` baru membandingkan sesuatu setelah proto ada di `master`.
