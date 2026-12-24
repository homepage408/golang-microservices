# Tahap 3: Auth dan User

- **Tanggal**: 2026-12-24
- **Status**: Draft
- **Prasyarat**: Tahap 2, dan tiga keputusan di [README](README.md#keputusan-yang-harus-pasti)
- **Semua tahap**: [README](README.md)

## 1. Tujuan dan cakupan

User bisa mendaftar, login, menjaga sesi, dan logout dengan aman, serta melihat profilnya.

- **Termasuk**: Seluruh `AuthService`, `GetMe`, middleware auth dan role, rate limit, perintah pengangkatan organizer.
- **Tidak termasuk**: Pengiriman event ke Kafka (Tahap 4), `GetContact` (Tahap 8).

Rancangan: [04 §4.2](../pre-coding/04-database.md#42-rotasi-refresh-token), [03 §2–5](../pre-coding/03-data-flow.md), [06 §2–4](../pre-coding/06-security.md#2-token-dan-sesi).

## 2. File

| File | Isi |
| :--- | :--- |
| `auth-service/internal/domain/` | `User`, `RefreshToken`, error domain |
| `auth-service/internal/usecase/` | `register.go`, `login.go`, `refresh.go`, `logout.go`, `account.go`, `ports.go` |
| `auth-service/internal/repository/` | User, refresh token, transaksi |
| `auth-service/internal/infrastructure/password/` | Argon2id dengan batas proses bersamaan |
| `auth-service/cmd/admin/` | Perintah `grant-organizer` dan `revoke-organizer` |
| `pkg/jwtx/` | Penerbit dan pemverifikasi RS256 |
| `pkg/outbox/writer.go` | Menulis baris outbox di dalam transaksi |
| `user-service/internal/` | `GetMe`, cache, client `GetAccount` |
| `gateway/internal/delivery/http/` | Handler auth dan user, cookie, middleware JWT, role, Origin, CORS |
| `gateway/internal/ratelimit/` | Limiter Redis dan cadangan lokal |

## 3. Langkah

- [ ] **1. Password.** Hash dalam format PHC, verifikasi, pengecekan parameter lama, semaphore yang menghormati context.
- [ ] **2. Register.** Hash dulu, baru buka transaksi. Email ganda dikenali dari nama constraint `users_email_lower_key`. Baris outbox `user.registered` sudah ditulis di sini dan akan terkirim setelah Tahap 4.
- [ ] **3. JWT.** `make keys` membuat kunci lokal. Pemverifikasi menerima kunci aktif dan sebelumnya.
- [ ] **4. Login.** Hash tiruan saat user tidak ada, dan pesan yang sama untuk semua kegagalan.
- [ ] **5. Rotasi dan reuse.** Usecase mengembalikan hasil dari dalam transaksi, lalu mengubahnya menjadi error **setelah** commit.
- [ ] **6. Logout.** Mencabut satu family, idempoten.
- [ ] **7. Cookie, Origin, CORS.** Satu fungsi membuat dan menghapus cookie, supaya `Path` dan atribut lainnya selalu sama.
- [ ] **8. Rate limit.** Script Lua atomik. Jika Redis gagal, pindah ke limiter lokal dengan ukuran map yang dibatasi.
- [ ] **9. `GetAccount` dan `GetMe`.** Cache → DB → fallback ke auth-service.
- [ ] **10. Role.** Middleware role di gateway, pemeriksaan ulang di service, dan perintah admin yang mencatat log audit.

## 4. Pola transaksi rotasi

```go
var outcome refreshOutcome
err := tx.Do(ctx, func(q Queries) error {
    // lock family, pakai token, atau revoke family
    outcome = ...
    return nil // nil = commit, termasuk saat reuse terdeteksi
})
if err != nil {
    return Tokens{}, err
}
if outcome.reused {
    return Tokens{}, domain.ErrInvalidRefreshToken
}
```

Mengembalikan error domain dari dalam `tx.Do` akan membatalkan pencabutan family.

## Kasus uji

| Yang diuji | Jenis | Cara |
| :--- | :--- | :--- |
| Rotasi | Integrasi | Token lama revoked, `replaced_by` terisi, family sama |
| Reuse tersimpan | Integrasi | Setelah error, baca DB lewat koneksi lain: semua token revoked |
| Refresh bersamaan | Integrasi | 20 goroutine, maksimal satu sukses, akhirnya nol token aktif |
| Batas umur sesi | Integrasi | `family_expires_at` diatur 1 jam lagi, token baru tidak melewatinya |
| Email ganda bersamaan | Integrasi | `A@x.io` dan `a@x.io`: satu 201, satu 409 |
| Verifikasi JWT | Unit | Ditolak: kedaluwarsa, `none`, HS256, `aud`, `iss`, `kid` salah |
| Cookie di logout | E2E | HTTP client dengan cookie jar mengirim cookie ke `/logout` |
| CSRF | Integrasi | Origin asing 403; tanpa Origin diterima |
| Rate limit tanpa Redis | Integrasi | Matikan Redis, login tetap dibatasi |
| Role | Integrasi | Setelah `grant-organizer` dan refresh, claim role berubah |
| Log bersih | Integrasi | Jalankan semua alur, cari token dan password di log: nihil |

## Selesai jika

- [ ] Semua kriteria Milestone 3 di PRD lulus lewat E2E
- [ ] `/users/me` berhasil tepat setelah register, padahal Kafka belum dipakai

## Risiko

- **Tahap ini paling sensitif.** Setelah selesai, jalankan `/cybersecurity diff` sebelum merge.
- **Argon2id membuat test lambat.** Pakai parameter ringan di unit test, dan parameter asli di satu test integrasi.
