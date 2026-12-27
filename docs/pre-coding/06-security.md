# 06 — Security

## 1. Batas kepercayaan

| Zona | Dipercaya? | Kontrol |
| :--- | :--- | :--- |
| Client → gateway | Tidak | TLS, validasi, rate limit, JWT, Origin |
| Provider bayar → gateway | Tidak, sampai tanda tangan terverifikasi | HMAC, batas waktu, deduplikasi |
| Gateway → service | Sebagian | Jaringan privat, mTLS, allowlist pemanggil |
| Service → DB/Redis/Kafka | Sebagian | Kredensial per service, hak akses minimum, TLS di produksi |

Service mempercayai `x-user-id` dari gateway. Artinya, siapa pun yang bisa memanggil port gRPC langsung bisa menyamar sebagai user mana pun. Karena itu:

- Port gRPC tidak pernah dipublikasikan ke luar jaringan internal.
- Di luar `ENV=local`, mTLS **wajib** dan service menolak start tanpa sertifikat.
- Interceptor memeriksa identitas sertifikat: setiap RPC punya daftar pemanggil, dan selain itu ditolak.

| RPC | Pemanggil yang diizinkan |
| :--- | :--- |
| `GetAccount` | user-service |
| `GetContact` | notification-service |
| `GetPayableBooking` | payment-service |
| Semua RPC lain | gateway |

## 2. Token dan sesi

### Access token

| Aspek | Keputusan |
| :--- | :--- |
| Algoritma | **RS256**, kunci minimal 2048 bit. Private key hanya ada di auth-service. |
| Claim | `iss`, `aud`, `sub` (user ID), `role`, `iat`, `exp`, `jti` |
| Verifikasi | Algoritma dikunci ke RS256; `iss`, `aud`, `exp`, dan `kid` wajib cocok; toleransi jam 30 detik |
| Rotasi kunci | Gateway menerima dua public key (aktif dan sebelumnya), dipilih lewat `kid` |
| Penyimpanan client | Di memori, bukan `localStorage` |

HS256 tidak dipilih karena gateway harus memegang secret yang sama, sehingga kebocoran di gateway berarti penyerang bisa membuat token sendiri.

### Refresh token

- 32 byte dari `crypto/rand`, di-encode Base64URL. DB hanya menyimpan SHA-256-nya.
- Hash cepat cukup aman di sini karena nilainya acak 256 bit, tidak seperti password.
- Berlaku 7 hari sejak rotasi terakhir, dengan batas umur sesi 30 hari.
- Sekali pakai. Pemakaian ulang mencabut seluruh family ([04-database.md](04-database.md#42-rotasi-refresh-token)).

### Cookie

`HttpOnly; Secure; SameSite=Lax; Path=/api/v1/auth`

> **Koreksi PRD v1.0.** Versi awal memakai `Path=/api/v1/auth/refresh`. Dengan path itu browser tidak mengirim cookie ke `/api/v1/auth/logout`, sehingga logout tidak bisa mencabut token.

## 3. CSRF dan CORS

- Hanya `/refresh` dan `/logout` yang diautentikasi lewat cookie. Endpoint lain memakai header `Authorization`, yang tidak dikirim otomatis oleh browser.
- Kedua endpoint itu dilindungi `SameSite=Lax` **dan** pemeriksaan header `Origin` terhadap allowlist. Request tanpa `Origin` diterima, karena client non-browser tidak mengirimnya.
- CORS memakai allowlist origin eksplisit dengan `credentials: true`. Wildcard membuat gateway gagal start.
- Jika frontend dan API berbeda *site*, cookie perlu `SameSite=None; Secure`, dan pemeriksaan Origin menjadi pertahanan utama.

## 4. Password

- **Argon2id**: memori 19 MiB, 2 iterasi, paralelisme 1, salt 16 byte, hasil 32 byte. Parameter disimpan bersama hash agar bisa dinaikkan nanti.
- Hash dibuat ulang saat login jika parameternya sudah ketinggalan.
- Jumlah proses hash bersamaan dibatasi (awal: 8 per instance). Jika penuh, balas `503`. Tanpa batas ini, banyak login bersamaan bisa menghabiskan memori.
- Panjang 12–128 karakter, tanpa aturan komposisi.
- Password baru ditolak jika ada di daftar sekitar 10.600 password bocor yang paling umum, tanpa membedakan huruf besar dan kecil.

## 5. Ancaman dan mitigasi

| Ancaman | Mitigasi |
| :--- | :--- |
| Brute force / credential stuffing | Rate limit per IP dan per email, Argon2id |
| Menebak email terdaftar lewat login | Pesan sama, dan hash tiruan tetap dihitung |
| Menebak email lewat register | `409` memang membocorkan ini. Diterima untuk MVP, dibatasi rate limit; solusi penuh butuh verifikasi email. |
| Pencurian refresh token | HttpOnly, rotasi, deteksi reuse |
| Pencurian access token | Masa berlaku 15 menit, tidak disimpan di storage |
| JWT palsu (`alg: none`, tukar algoritma) | Algoritma dikunci |
| Mengakses data user lain (IDOR) | ID user hanya dari JWT, `GetMe` tanpa parameter ID |
| Menaikkan role sendiri | DTO eksplisit, field tak dikenal ditolak, role ditentukan server |
| Mendaftar lebih dulu dengan email calon organizer | Perintah admin menampilkan akunnya dan meminta konfirmasi. Operator mencocokkan `user_id` dengan orangnya, karena email belum diverifikasi. |
| Email berisi perintah shell | Register hanya menerima huruf, angka, dan `. _ % + ' -` sebelum `@`; Makefile meneruskan email lewat environment |
| SQL injection | Query berparameter `pgx` |
| Memalsukan IP untuk lolos rate limit | `SetTrustedProxies` eksplisit, default tidak mempercayai proxy mana pun |
| Request besar atau lambat | Batas body 1 MiB, timeout baca/tulis HTTP, batas ukuran pesan gRPC |
| Bocor lewat error atau log | Error generik ke client, redaksi di logger |
| Event palsu di Kafka | SASL dan ACL per service di produksi: hanya payment-service boleh menulis `payment.*` |
| Webhook palsu ("sudah dibayar") | Verifikasi HMAC, cocokkan jumlah dan mata uang |
| Webhook lama dikirim ulang | Timestamp maksimal 5 menit, ID event unik |
| Mengubah harga | Harga dan total dihitung server; field harga dari client ditolak |
| Menjual melebihi stok | Update bersyarat dan constraint `reserved + sold <= total` |
| Menimbun tiket tanpa membayar | Login wajib, satu pesanan pending per event, maksimal 4 tiket, kedaluwarsa 10 menit, rate limit. Banyak akun palsu **belum** tercegah di MVP. |
| Membayar pesanan orang lain dengan ID tebakan | Kepemilikan diperiksa di booking-service |

## 6. Rate limiting

- Algoritma GCRA (setara token bucket) di Redis, dijalankan atomik lewat Lua. Jatah terisi lagi sedikit demi sedikit, bukan sekaligus di akhir periode.
- Alamat IPv6 dihitung per /64, karena satu pelanggan biasanya mendapat blok sebesar itu.
- Key memakai hash email, bukan email asli.
- Login dihitung ketat per pasangan email dan IP, lalu lebih longgar per email. Dengan begitu satu alamat tidak bisa menghabiskan jatah pemilik akun. Penyerang dengan enam alamat atau lebih masih bisa.
- Jika Redis mati, gateway memakai limiter lokal di memori. Batasnya menjadi per instance, tetapi endpoint login tidak pernah terbuka tanpa batas.

## 7. Secret

| Secret | Pemegang |
| :--- | :--- |
| JWT private key | auth-service |
| Password DB aplikasi | Masing-masing service |
| Password DB migrator | Job migrasi saja |
| Password Redis | gateway, user-service, event-service |
| Kredensial Kafka | Semua service kecuali gateway |
| API key provider bayar dan secret webhook | payment-service |
| Kredensial SMTP | notification-service |
| Private key mTLS | Masing-masing service |

- Dimuat dari environment variable; di produksi diisi oleh secret manager.
- `.env` dan salinannya (`.env.*`) tidak di-commit. `.env.example` hanya berisi nama variabel dan nilai yang bukan rahasia.
- Service gagal start jika secret kosong, atau jika `COOKIE_SECURE=false` di luar `ENV=local`.

## 8. Logging keamanan

**Dicatat:** webhook ditolak, jumlah pembayaran tidak cocok, refund, perubahan role, publikasi event, login berhasil/gagal, register, logout, `refresh_token_reuse`, rate limit terlampaui, pemanggil gRPC ditolak. Sertakan `request_id`, `user_id` jika ada, dan IP.

**Tidak pernah dicatat:** password, access/refresh token, kode tiket, secret webhook, header `Authorization` dan `Cookie`, isi body endpoint auth. Email hanya dicatat dalam bentuk hash.

## 9. Pemeriksaan otomatis di CI

`govulncheck` untuk dependensi, `gosec` lewat golangci-lint, dan pemindaian secret.

## 10. Otorisasi

| Role | Boleh |
| :--- | :--- |
| `user` | Memesan, membayar, dan melihat pesanannya sendiri |
| `organizer` | Semua hak `user`, ditambah mengelola event miliknya sendiri |
| `admin` | Belum punya endpoint di MVP |

- Role diperiksa di gateway **dan** di service. Kepemilikan selalu diperiksa di query, misalnya `WHERE id = $1 AND user_id = $2`.
- Data milik orang lain dijawab `404`, supaya keberadaannya tidak bocor.
- Role hanya bisa diubah lewat perintah `make grant-organizer EMAIL=...` di lingkungan server. Tidak ada jalur API untuk menaikkan role. Setiap perubahan tercatat di tabel `role_changes` bersama user sistem operasi yang menjalankannya.
- Role baru berlaku setelah token di-refresh, maksimal 15 menit. Hal yang sama berlaku saat role dicabut.

## 11. Pembayaran

- **Data kartu tidak pernah melewati sistem ini.** User membayar di halaman provider.
- Tanda tangan dihitung dari body mentah dan dibandingkan dengan `hmac.Equal`. Verifikasi dilakukan di payment-service, sehingga gateway tidak memegang secret-nya.
- Jika jumlah atau mata uang di webhook tidak cocok, pembayaran masuk `review_required`: tiket tidak terbit, dan dananya tetap terlacak sampai di-refund.
- Setiap perubahan status tercatat di tabel audit yang hanya bisa ditambah oleh aplikasi. Perintah admin wajib menyertakan nama operator dan alasan.
- Tagihan dan refund dikirim ke provider dengan `payment_id` sebagai idempotency key.
- Provider simulasi ditolak saat `ENV=production`: payment-service gagal start.
- `checkout_url` dari provider harus HTTPS dan domainnya ada di allowlist (kecuali di lokal).

## 12. Kode tiket

- Acak 128 bit dari `crypto/rand`, sehingga tidak bisa ditebak.
- Hanya tampil untuk pemilik pesanan setelah login. Tidak masuk ke log, Kafka, atau email.
- Disimpan apa adanya di database karena harus bisa ditampilkan lagi. Siapa pun yang bisa membaca `booking_db` bisa membaca kodenya.

## 13. Checklist sebelum rilis

- [ ] mTLS aktif dan port gRPC tidak bisa diakses dari luar
- [ ] Origin CORS dan trusted proxy sesuai domain produksi
- [ ] Uji reuse, refresh bersamaan, dan logout lulus
- [ ] JWT dengan algoritma, `aud`, atau `kid` salah ditolak
- [ ] Header `x-user-id` kiriman client terbukti dibuang
- [ ] Tidak ada token atau password di log
- [ ] Role DB aplikasi tidak bisa mengubah skema
- [ ] Webhook dengan tanda tangan salah, timestamp lama, atau jumlah berbeda ditolak
- [ ] User A tidak bisa melihat, membatalkan, atau membayar pesanan user B
- [ ] Organizer A tidak bisa mengubah event organizer B
- [ ] Uji rebutan stok lulus
- [ ] Provider simulasi tidak bisa aktif di produksi
