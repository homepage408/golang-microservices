# Product Requirements Document (PRD)
## Golang Microservices Boilerplate (Gin + gRPC/Protobuf)

| Atribut | Detail |
| :--- | :--- |
| **Nama Produk** | Go-Micro Boilerplate (Golang + Gin + Protobuf/gRPC) |
| **Versi Dokumen** | 1.0 |
| **Status** | Draft / Ready for Development |
| **Bahasa & Stack Utama** | Go (Golang), Gin, Protocol Buffers (gRPC), PostgreSQL, Redis, Kafka |

---

## 1. Latar Belakang & Tujuan

### 1.1 Latar Belakang
Membangun arsitektur *microservices* dari nol berulang kali memakan waktu dan berisiko menghasilkan struktur kode yang tidak konsisten, manajemen koneksi yang bocor (*connection leak*), serta implementasi autentikasi yang rentan.

### 1.2 Tujuan Produk
Menyediakan *boilerplate* *microservices* berbasis Golang yang siap pakai (*production-ready foundation*), terstandarisasi, mudah diperluas, dan aman dengan fitur inti:
* Sentralisasi *routing* dan autentikasi melalui **API Gateway** berbasis **Gin**.
* Komunikasi internal berkinerja tinggi antar-*service* menggunakan **Protobuf (gRPC)**.
* Mekanisme autentikasi modern menggunakan **JWT Access Token** dan **Refresh Token Rotation** berbasis *cookie* yang aman.
* Arsitektur kode bersih (**Clean Architecture**) dengan **Dependency Injection (DI)** yang rapi.
* Manajemen koneksi **Database Pool**, **Redis**, dan **Kafka** yang terukur dan mudah dikonfigurasi.

---

## 2. Arsitektur Sistem & Ruang Lingkup

### 2.1 Pola Komunikasi
* **Client ↔ API Gateway:** Menggunakan **REST API (HTTP/JSON)** melalui framework **Gin**.
* **API Gateway ↔ Internal Services:** Menggunakan **gRPC (Protocol Buffers)**.
* **Internal Service ↔ Internal Service:**
  * Sinkron: **gRPC (Protobuf)**.
  * Asinkron (*event-driven*): **Apache Kafka** (dapat diadaptasi ke NATS/RabbitMQ melalui *interface* di *layer* `infrastructure/broker`).

```text
[ Client (Web/Mobile) ]
         │
         │ REST API (HTTP/JSON + HttpOnly Cookie)
         ▼
[ API Gateway (Gin) ]  <--- Central Auth Middleware (JWT Verify) & Rate Limiter (Redis)
         │
         │ gRPC / Protobuf
         ├──────────────────────┬──────────────────────┐
         ▼                      ▼                      ▼
  [ Auth Service ]       [ User Service ]      [ Core/Sample Service ]
         │                      │                      │
    ┌────┴────┐            ┌────┴────┐            ┌────┴────┐
    ▼         ▼            ▼         ▼            ▼         ▼
PostgreSQL  Redis      PostgreSQL  Kafka      PostgreSQL  Kafka
(DB Pool)  (Cache)     (DB Pool)  (Pub/Sub)   (DB Pool)  (Pub/Sub)
```

### 2.2 Komponen dalam Boilerplate (MVP)
1. **API Gateway (`gateway`):** Satu-satunya pintu masuk eksternal, menangani CORS, *logging*, validasi JWT, *cookie forwarding*, dan translasi HTTP/JSON ke gRPC.
2. **Auth Service (`auth-service`):** Menangani registrasi, login, penerbitan JWT, rotasi *refresh token*, dan *logout*.
3. **Sample Domain Service (`user-service`):** Contoh *service* bisnis untuk memvalidasi komunikasi gRPC antar-*service*, koneksi DB Pool, Redis, dan Kafka.
4. **Shared Proto (`proto/`):** Repositori/folder terpusat untuk definisi `.proto` dan *generated Go stubs*.
5. **Shared Packages (`pkg/`):** Utilitas lintas-*service* (logger, error handling, JWT helper, config loader, interceptor gRPC).

---

## 3. Kebutuhan Fungsional (Functional Requirements)

### 3.1 API Gateway (Gin)
* Menyediakan *reverse/proxy handler* REST API yang terpusat di bawah *prefix* `/api/v1/...`.
* Mengimplementasikan *middleware* global: *Request ID*, *Structured Logging*, *Recovery*, *CORS* (mengizinkan `credentials: true` agar *cookie* terkirim).
* Memvalidasi `access_token` (JWT) di *middleware* Gateway sebelum meneruskan *request* ke *downstream service* melalui *gRPC metadata* (misal: `x-user-id`, `x-user-role`).
* Menyediakan *endpoint* kesehatan sistem (`GET /healthz` dan `GET /readyz`).

### 3.2 Sistem Autentikasi & Rotasi Refresh Token
| Aspek | Spesifikasi Teknis |
| :--- | :--- |
| **Access Token** | **JWT** (algoritma `HS256` atau `RS256`), masa aktif pendek (**15 menit**). Dikirim di *response body* JSON dan dikirim balik oleh *client* via header `Authorization: Bearer <token>`. |
| **Refresh Token** | **Random string** kriptografis (min. 32–64 *byte* dari `crypto/rand`, di-*encode* ke Base64URL/Hex). Masa aktif panjang (**7–30 hari**). |
| **Penyimpanan Server** | Disimpan di **database (PostgreSQL)** dalam bentuk **hash (SHA-256)** agar tidak terekspos jika DB bocor, dilengkapi kolom: `id`, `user_id`, `token_hash`, `family_id`, `is_revoked`, `expires_at`, `created_at`, `replaced_by`. |
| **Penyimpanan Client** | Langsung dipasang oleh Gateway melalui header `Set-Cookie` dengan flag: `HttpOnly=true`, `Secure=true` (nonaktif hanya saat `ENV=local`), `SameSite=Lax` (atau `Strict`/`None` sesuai kebutuhan domain), `Path=/api/v1/auth/refresh`. |
| **Alur Refresh** | Saat *client* memanggil `POST /api/v1/auth/refresh`, Gateway **langsung membaca *refresh token* dari Cookie** (bukan dari *body* JSON), lalu mengirimkannya ke `auth-service` via gRPC. |
| **Mekanisme Rotasi** | 1. Validasi token di DB (eksistensi, belum kedaluwarsa, `is_revoked == false`).<br>2. Tandai token lama sebagai *revoked* dan catat `replaced_by`.<br>3. Buat *random string* baru dan simpan ke DB dalam `family_id` yang sama.<br>4. Terbitkan JWT `access_token` baru + set `refresh_token` baru di Cookie.<br>5. **Reuse Detection:** Jika token yang sudah *revoked* digunakan kembali, seluruh token dalam `family_id` tersebut langsung di-*revoke* (pencegahan *token theft*). |

### 3.3 Endpoint API Gateway Minimal (Auth)
* `POST /api/v1/auth/register` — Registrasi user baru.
* `POST /api/v1/auth/login` — Mengembalikan `access_token` di JSON & memasang `refresh_token` di Cookie.
* `POST /api/v1/auth/refresh` — Membaca `refresh_token` dari Cookie, melakukan rotasi, mengembalikan `access_token` baru & menimpa Cookie lama.
* `POST /api/v1/auth/logout` — Membaca `refresh_token` dari Cookie, melakukan *revoke* di DB, dan menghapus Cookie (`MaxAge=-1`).
* `GET /api/v1/users/me` — *Protected route* contoh yang membutuhkan JWT valid.

---

## 4. Arsitektur Kode (Clean Architecture) & Dependency Injection

### 4.1 Struktur Direktori Standar (Per Service)
Setiap *service* mengikuti prinsip **Clean Architecture** dengan arah dependensi ke dalam (*inner layer* tidak boleh mengimpor *outer layer*):

```text
services/<service-name>/
├── cmd/
│   └── main.go                 # Entrypoint, bootstrapping, & graceful shutdown
├── internal/
│   ├── config/                 # Load & validasi env variable (Viper/envconfig)
│   ├── domain/                 # Enterprise entities, value objects, & domain errors
│   ├── usecase/                # Business logic & port interfaces (repo, cache, broker)
│   ├── repository/             # Implementasi DB (PostgreSQL) & Redis
│   ├── delivery/
│   │   ├── grpc/               # gRPC handler & server setup (untuk internal service)
│   │   └── http/               # Gin handler, router, middleware (khusus API Gateway)
│   ├── infrastructure/         # Koneksi teknis: DB Pool, Redis client, Kafka producer/consumer
│   └── container/              # Dependency Injection container / wiring
└── Makefile
```

### 4.2 Strategi Dependency Injection (DI)
Untuk memudahkan pengaturan koneksi, pengujian (*unit test* dengan *mock*), dan siklus hidup aplikasi (*graceful shutdown*), gunakan **Google Wire** (compile-time DI) atau **Manual Constructor Injection** di folder `internal/container/`:
* Semua dependensi eksternal (`DBPool`, `RedisClient`, `KafkaProducer`, `gRPCClient`) dibuat satu kali di *container* dan diinjeksikan melalui *constructor* (`NewUserRepository(dbPool)`, `NewUserUsecase(repo, cache, producer)`).
* Setiap *service* mendaftarkan *cleanup function* (mis. `dbPool.Close()`, `redis.Close()`, `kafkaProducer.Close()`) yang dieksekusi berurutan saat menerima sinyal `SIGINT` / `SIGTERM`.
* *Usecase* hanya bergantung pada `interface` (bukan *struct* konkret DB/Redis/Kafka) sehingga koneksi mudah diganti di masa depan.

---

## 5. Spesifikasi Koneksi Infrastruktur & Database Pooling

### 5.1 Konfigurasi Database Connection Pool (PostgreSQL via `pgxpool` atau `database/sql`)
Jumlah koneksi yang **selalu aktif (*idle/min pool*)** harus disesuaikan agar *latency* rendah tanpa membanjiri `max_connections` PostgreSQL (default PostgreSQL umumnya `100` koneksi).

Rekomendasi nilai default per *instance service* (wajib bisa diatur via `.env`):

| Parameter (`database/sql` / `pgxpool`) | Nilai Default (Dev) | Nilai Default (Prod/Service) | Penjelasan & Alasan |
| :--- | :---: | :---: | :--- |
| `DB_MIN_OPEN_CONNS` / `MinConns` | `2` | **`5`** | Jumlah koneksi yang **selalu dijaga aktif (standby)** meskipun trafik sedang sepi, untuk menghindari *cold-start latency*. |
| `DB_MAX_IDLE_CONNS` | `5` | **`10`** | Maksimal koneksi menganggur yang tetap disimpan di *pool*. (Idealnya ≥ `MinConns` dan sekitar 25%–50% dari `MaxOpenConns`). |
| `DB_MAX_OPEN_CONNS` / `MaxConns` | `10` | **`25`** | Batas maksimal koneksi simultan per *replica service*. Jika *service* di-*scale* menjadi 3 *replica*, total maks = `3 × 25 = 75` (masih aman di bawah limit 100 atau gunakan PgBouncer). |
| `DB_CONN_MAX_LIFETIME` | `30m` | **`30m`** | Waktu maksimal sebuah koneksi boleh dipakai sebelum di-*recycle* (mencegah *stale connection* di *load balancer*/NAT). |
| `DB_CONN_MAX_IDLE_TIME` | `5m` | **`5m`** | Koneksi menganggur di atas batas `MinConns` akan ditutup setelah 5 menit tidak digunakan. |
| `DB_HEALTH_CHECK_PERIOD` | `1m` | **`1m`** | Khusus `pgxpool`, mengecek kesehatan koneksi aktif di *pool* secara berkala. |

> **Catatan Skalabilitas:** Rumus aman untuk menentukan `MaxConns` per *service* adalah:  
> `(max_connections_DB - reserved_admin_conns) / jumlah_total_instance_service`.  
> Jika total *replica* seluruh *microservices* sudah melebihi 10–15 *pod*, tambahkan **PgBouncer** di depan PostgreSQL.

### 5.2 Koneksi Redis
* Menggunakan library `github.com/redis/go-redis/v9`.
* **Pool Config:** `PoolSize` (default: `10–20`), `MinIdleConns` (default: **`3–5`** koneksi selalu aktif), `DialTimeout` (`5s`), `ReadTimeout` (`3s`), `WriteTimeout` (`3s`).
* **Kegunaan Awal di Boilerplate:**
  * *Rate limiting* di API Gateway.
  * *Caching* data profil/sesi ringan.
  * *Token blacklist* opsional (jika butuh *instant revoke* untuk *access_token* sebelum 15 menit habis).

### 5.3 Koneksi Kafka (Message Broker)
* Menggunakan library `github.com/segmentio/kafka-go` atau `github.com/IBM/sarama` (dibungkus di balik *interface* `MessageProducer` & `MessageConsumer` agar mudah ditukar ke NATS/RabbitMQ jika perlu).
* **Producer Config:** Mendukung *acks* (`RequireAll`/`RequireOne`), *compression* (Snappy/LZ4), *retry mechanism*, dan *async/sync publish*.
* **Consumer Config:** Berbasis *Consumer Group*, mendukung *manual commit* setelah proses bisnis sukses, *graceful shutdown* agar tidak memutus pesan yang sedang diproses, dan pola dasar *Dead Letter Queue (DLQ)* untuk pesan yang gagal berulang.
* **Contoh Event Awal:** `auth-service` mem-*publish* event `user.registered` ke topik Kafka, lalu `user-service` (atau *notification-service*) melakukan *consume* event tersebut.

---

## 6. Kebutuhan Non-Fungsional (Non-Functional Requirements)

* **Keamanan (Security):**
  * Password di-*hash* dengan **Argon2id** atau **bcrypt**.
  * Refresh token di DB hanya disimpan dalam bentuk hash (**SHA-256**).
  * Validasi input ketat menggunakan `go-playground/validator` di *layer* HTTP/gRPC.
  * Semua *secret* (JWT key, DB password, Redis password) dimuat dari *environment variable* (`.env` hanya untuk lokal, tidak di-*commit* ke Git).
* **Observability:**
  * *Structured logging* (JSON) menggunakan `slog` (bawaan Go) atau `zap`, menyertakan `request_id`/`trace_id` dari Gateway hingga ke *internal service* via gRPC metadata.
  * *Global gRPC interceptor* untuk mencatat latensi setiap *RPC call* dan *panic recovery*.
* **Developer Experience (DX):**
  * Tersedia `docker-compose.yml` untuk menyalakan **PostgreSQL, Redis, dan Kafka (mode KRaft tanpa Zookeeper)** dalam satu perintah.
  * Tersedia `Makefile` berisi perintah standar: `make proto` (generate `.pb.go`), `make run-gateway`, `make run-auth`, `make migrate-up`, dan `make test`.
  * Tersedia file migrasi SQL (`golang-migrate`) khususnya untuk tabel `users` dan `refresh_tokens`.

---

## 7. Kriteria Penerimaan (Acceptance Criteria / Milestone)

* **Milestone 1 — Fondasi & Infrastruktur:**
  * `docker-compose up -d` berhasil menjalankan PostgreSQL, Redis, dan Kafka dengan *healthcheck* hijau.
  * Koneksi DB Pool, Redis, dan Kafka berhasil terinisialisasi melalui *DI Container* dan tertutup rapi saat aplikasi dimatikan.
* **Milestone 2 — Protobuf & Komunikasi Antar-Service:**
  * `make proto` menghasilkan *stub* Go tanpa error untuk `auth.proto` dan `user.proto`.
  * API Gateway (Gin) berhasil memanggil `auth-service` dan `user-service` melalui gRPC.
* **Milestone 3 — Auth & Cookie Rotation:**
  * Login menghasilkan JWT `access_token` di body JSON dan memasang `refresh_token` di Cookie `HttpOnly`.
  * Memanggil `/api/v1/auth/refresh` tanpa mengirim *body* apa pun (hanya mengandalkan Cookie) berhasil mengeluarkan `access_token` baru dan mengganti nilai Cookie dengan *refresh token* baru sementara token lama di DB berubah menjadi `revoked`.
  * Menggunakan ulang *refresh token* lama memicu pembatalan seluruh *token family* user tersebut.
* **Milestone 4 — Event-Driven Smoke Test:**
  * Registrasi user baru berhasil mem-*publish* event ke Kafka dan terbaca oleh *consumer* di *service* tujuan.
