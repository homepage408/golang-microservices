# 05 — Kontrak API, gRPC, dan Event

## 1. REST (client ↔ gateway)

| Method & path | Auth | Rate limit awal | Sukses |
| :--- | :--- | :--- | :--- |
| `POST /api/v1/auth/register` | Publik | 5/jam per IP | `201` |
| `POST /api/v1/auth/login` | Publik | 10/menit per IP, 5/menit per email dari satu IP, 30/menit per email dari semua IP | `200` + cookie |
| `POST /api/v1/auth/refresh` | Cookie | 30/menit per IP | `200` + cookie baru |
| `POST /api/v1/auth/logout` | Cookie | 30/menit per IP | `204` + cookie dihapus |
| `GET /api/v1/users/me` | Bearer JWT | 120/menit per user | `200` |
| `GET /api/v1/events` | Publik | 60/menit per IP | `200` |
| `GET /api/v1/events/{id}` | Publik | 60/menit per IP | `200` |
| `GET /api/v1/events/{id}/availability` | Publik | 60/menit per IP | `200` |
| `POST /api/v1/bookings` | Bearer JWT | 10/menit per user | `201` |
| `GET /api/v1/bookings` | Bearer JWT | 60/menit per user | `200` |
| `GET /api/v1/bookings/{id}` | Bearer JWT, pemilik | 60/menit per user | `200` |
| `POST /api/v1/bookings/{id}/cancel` | Bearer JWT, pemilik | 10/menit per user | `200` |
| `POST /api/v1/bookings/{id}/payments` | Bearer JWT, pemilik | 10/menit per user | `201` |
| `GET /api/v1/organizer/events` | `organizer` | 60/menit per user | `200` |
| `POST /api/v1/organizer/events` | `organizer` | 20/menit per user | `201` |
| `PATCH /api/v1/organizer/events/{id}` | `organizer`, pemilik | 20/menit per user | `200` |
| `PUT /api/v1/organizer/events/{id}/ticket-types` | `organizer`, pemilik | 20/menit per user | `200` |
| `POST /api/v1/organizer/events/{id}/publish` | `organizer`, pemilik | 20/menit per user | `200` |
| `POST /api/v1/webhooks/payments/{provider}` | Tanda tangan HMAC | 600/menit per IP | `200` |
| `GET /healthz` | Publik | Tidak ada | `200` |
| `GET /readyz` | Publik | Tidak ada | `200` atau `503` |

### 1.1 Request dan response

**Register**

```json
{ "email": "budi@example.com", "password": "minimal-12-karakter", "full_name": "Budi" }
```

```json
{ "data": { "user_id": "0193...", "email": "budi@example.com", "full_name": "Budi" } }
```

Register tidak otomatis login.

**Login** menerima `email` dan `password`. **Refresh** tidak menerima body. Keduanya mengembalikan bentuk yang sama, dan refresh token tidak pernah muncul di JSON:

```json
{ "data": { "access_token": "<jwt>", "token_type": "Bearer", "expires_in": 900 } }
```

```http
Set-Cookie: refresh_token=<acak>; Path=/api/v1/auth; HttpOnly; Secure; SameSite=Lax; Max-Age=604800
```

**Logout** bersifat idempoten: tetap `204` walau cookie tidak ada atau token sudah tidak berlaku. Jika auth-service sedang mati, balasannya `503` dan cookie dipertahankan, supaya client bisa mencoba lagi.

**Users/me**

```json
{ "data": { "user_id": "0193...", "email": "budi@example.com", "full_name": "Budi", "created_at": "2026-12-24T10:00:00Z" } }
```

### 1.2 Validasi

| Field | Aturan |
| :--- | :--- |
| `email` | Format email, maksimal 254 karakter, di-trim lalu diubah ke huruf kecil |
| `password` | 12–128 karakter, tidak di-trim |
| `full_name` | 1–100 karakter setelah di-trim |
| `title` event | 3–150 karakter setelah di-trim |
| `venue`, `city` | 1–150 dan 1–100 karakter setelah di-trim |
| `description` | Maksimal 5000 karakter, boleh berisi baris baru |
| Jenis tiket | Maksimal 10 per event, nama 1–50 karakter dan tidak boleh sama (huruf besar/kecil dianggap sama) |
| `price_amount`, `quota` | 1–1.000.000.000 rupiah dan 1–100.000 |
| Waktu | RFC 3339, disimpan sampai ketelitian detik; akhir harus setelah awal |
| `q`, `limit` | Maksimal 100 karakter; 1–50, default 20 |
| Body | Maksimal 1 MiB, `Content-Type: application/json`, field tak dikenal ditolak (kecuali webhook) |

### 1.3 Format error

```json
{
  "error": {
    "code": "VALIDATION_FAILED",
    "message": "Request tidak valid",
    "request_id": "0193...",
    "details": [{ "field": "email", "reason": "email" }]
  }
}
```

| HTTP | `code` | gRPC | Kapan |
| :---: | :--- | :--- | :--- |
| 400 | `VALIDATION_FAILED` | `INVALID_ARGUMENT` | Input salah |
| 401 | `INVALID_CREDENTIALS` | `UNAUTHENTICATED` | Email atau password salah, atau akun nonaktif |
| 401 | `INVALID_ACCESS_TOKEN` | Tidak ada (di gateway) | JWT hilang, salah, atau kedaluwarsa |
| 401 | `INVALID_REFRESH_TOKEN` | `UNAUTHENTICATED` | Token tidak ada, kedaluwarsa, atau *reuse* |
| 401 | `INVALID_SIGNATURE` | `UNAUTHENTICATED` | Tanda tangan webhook salah atau kedaluwarsa |
| 403 | `FORBIDDEN` | `PERMISSION_DENIED` | Role tidak sesuai |
| 403 | `ORIGIN_NOT_ALLOWED` | Tidak ada (di gateway) | Origin tidak ada di allowlist |
| 404 | `NOT_FOUND` | `NOT_FOUND` | Data tidak ada, **atau milik user lain** |
| 405 | `METHOD_NOT_ALLOWED` | Tidak ada (di gateway) | Path ada, tetapi method-nya salah |
| 409 | `EMAIL_ALREADY_REGISTERED` | `ALREADY_EXISTS` | Email sudah dipakai |
| 409 | `EVENT_NOT_EDITABLE` | `FAILED_PRECONDITION` | Event sudah dipublikasikan |
| 409 | `EVENT_NOT_PUBLISHABLE` | `FAILED_PRECONDITION` | Belum ada jenis tiket, atau jadwal sudah lewat |
| 409 | `TICKETS_UNAVAILABLE` | `FAILED_PRECONDITION` | Stok habis, di luar masa penjualan, atau stok belum siap |
| 409 | `PENDING_BOOKING_EXISTS` | `ALREADY_EXISTS` | Masih ada pesanan yang belum dibayar untuk event ini |
| 409 | `IDEMPOTENCY_KEY_REUSED` | `ALREADY_EXISTS` | Key sama dengan isi berbeda |
| 409 | `BOOKING_NOT_PAYABLE` | `FAILED_PRECONDITION` | Pesanan sudah dibayar, batal, atau kedaluwarsa |
| 409 | `BOOKING_NOT_CANCELLABLE` | `FAILED_PRECONDITION` | Pesanan tidak lagi menunggu pembayaran |
| 429 | `RATE_LIMITED` | Tidak ada (di gateway) | Melewati batas, disertai `Retry-After` |
| 500 | `INTERNAL` | `INTERNAL` | Error tak terduga, detail hanya di log |
| 503 | `SERVICE_UNAVAILABLE` | `UNAVAILABLE` | Service tujuan mati atau kelebihan beban |
| 504 | `UPSTREAM_TIMEOUT` | `DEADLINE_EXCEEDED` | Melewati batas waktu |

*Reuse* sengaja tidak dibedakan di response; kejadiannya hanya dicatat di log keamanan. Kode domain dikirim antar-service lewat `google.rpc.ErrorInfo.reason`.

### 1.4 Tiket: request dan response

**Daftar event:** `GET /events?q=jazz&city=Bandung&from=2027-01-01T00:00:00Z&limit=20&cursor=...`. `limit` maksimal 50. Response membawa `next_cursor`, kosong jika sudah habis. Hanya event yang sudah dipublikasikan dan belum selesai yang muncul, tanpa `description`. `city` harus sama persis, tanpa membedakan huruf besar dan kecil.

```json
{
  "data": {
    "events": [{
      "event_id": "0193...",
      "title": "Konser Jazz",
      "venue": "Sabuga",
      "city": "Bandung",
      "starts_at": "2027-01-02T19:00:00Z",
      "ends_at": "2027-01-02T21:00:00Z",
      "status": "published",
      "ticket_types": [{
        "ticket_type_id": "0193...", "name": "Reguler", "price_amount": 250000, "currency": "IDR", "quota": 100,
        "sales_start_at": "2026-12-28T00:00:00Z", "sales_end_at": "2027-01-02T18:00:00Z"
      }]
    }],
    "next_cursor": ""
  }
}
```

**Detail event** dan semua endpoint organizer yang mengubah event mengembalikan satu objek event dengan bentuk yang sama, ditambah `description`. Detail tetap bisa dibuka setelah event selesai.

**Membuat event** mengirim `title`, `description`, `venue`, `city`, `starts_at`, dan `ends_at`. `PATCH` memakai field yang sama; field yang tidak dikirim atau bernilai `null` tidak berubah.

**Mengatur jenis tiket** mengganti seluruh daftar, sehingga ID jenis tiket ikut berganti:

```json
{ "ticket_types": [{ "name": "Reguler", "price_amount": 250000, "quota": 100, "sales_start_at": "2026-12-28T00:00:00Z", "sales_end_at": "2027-01-02T18:00:00Z" }] }
```

**Mempublikasikan** tanpa body. Setelah itu event, harga, dan kuota **tidak bisa diubah lagi**, jadi client perlu meminta konfirmasi. Jika syaratnya belum terpenuhi, `409 EVENT_NOT_PUBLISHABLE` menyebutkan alasannya di `details`.

**Ketersediaan** mengembalikan sisa tiket per jenis: `{ "data": { "event_id": "0193...", "ticket_types": [{ "ticket_type_id": "0193...", "remaining": 37 }] } }`. Beberapa saat setelah publikasi jawabannya bisa `404`, karena stoknya belum sampai di booking-service. Client menganggapnya "belum tersedia".

**Membuat pesanan** wajib menyertakan header `Idempotency-Key` (16–100 karakter ASCII tanpa spasi, disarankan UUID). Client memakai key yang sama saat mengulang request yang gagal di jaringan.

```json
{ "event_id": "0193...", "items": [{ "ticket_type_id": "0193...", "quantity": 2 }] }
```

```json
{
  "data": {
    "booking_id": "0193...",
    "event_id": "0193...",
    "event_title": "Konser Jazz",
    "status": "pending_payment",
    "total_amount": 500000,
    "currency": "IDR",
    "expires_at": "2027-01-02T10:10:00Z",
    "items": [{ "ticket_type_id": "0193...", "name": "Reguler", "quantity": 2, "unit_price": 250000 }],
    "tickets": []
  }
}
```

- Satu pesanan hanya untuk satu event, total maksimal 4 tiket, dan jenis tiket tidak boleh berulang.
- Harga tidak diterima dari client.
- Mengulang request dengan key yang sama selalu mengembalikan pesanan pertama, walaupun pesanan itu sudah dibatalkan atau kedaluwarsa. Untuk memesan lagi, client memakai key baru.
- Daftar pesanan (`GET /bookings`) berisi `bookings` dan `next_cursor`, tanpa `tickets`. Kode tiket hanya muncul di detail.
- `tickets` terisi setelah status `confirmed`. Client memantau lewat `GET /bookings/{id}`.

**Membayar:** `POST /bookings/{id}/payments` tanpa body. Jika sudah ada pembayaran `pending`, pembayaran itu yang dikembalikan. `409 BOOKING_NOT_PAYABLE` juga dibalas jika pesanan berakhir kurang dari 1 menit lagi. Jika provider tidak menjawab, balasannya `503` dan client boleh mengulang.

```json
{ "data": { "payment_id": "0193...", "status": "pending", "checkout_url": "https://...", "expires_at": "2027-01-02T10:10:00Z" } }
```

**Webhook** membawa header `X-Webhook-Timestamp` dan `X-Webhook-Signature`, yaitu HMAC-SHA256 dari `timestamp + "." + body mentah`. Tanda tangan ditulis sebagai hex, dan timestamp (detik Unix) paling jauh berselisih 5 menit. Isinya `id`, `type` (`charge.paid` atau `charge.failed`), `charge_id`, `reference` (ID pembayaran), `amount`, dan `currency`. Jenis lain dicatat dan diabaikan. Response `200` baru dikirim setelah data tersimpan. Format ini milik provider simulasi; provider asli punya adapter sendiri.

## 2. gRPC (internal)

`proto/auth/v1/auth.proto`

```proto
syntax = "proto3";

package auth.v1;

import "google/protobuf/timestamp.proto";

option go_package = "github.com/homepage408/golang-microservices/gen/auth/v1;authv1";

service AuthService {
  rpc Register(RegisterRequest) returns (RegisterResponse);
  rpc Login(LoginRequest) returns (LoginResponse);
  rpc Refresh(RefreshRequest) returns (RefreshResponse);
  rpc Logout(LogoutRequest) returns (LogoutResponse);
  // Internal: hanya untuk user-service, tidak diekspos gateway.
  rpc GetAccount(GetAccountRequest) returns (GetAccountResponse);
}

message TokenPair {
  string access_token = 1;
  int64 access_expires_in_seconds = 2;
  string refresh_token = 3;
  google.protobuf.Timestamp refresh_expires_at = 4;
}

message RegisterRequest {
  string email = 1;
  string password = 2;
  string full_name = 3;
}

message RegisterResponse {
  string user_id = 1;
  string email = 2;
  string full_name = 3;
}

message LoginRequest {
  string email = 1;
  string password = 2;
}

message LoginResponse {
  TokenPair tokens = 1;
}

message RefreshRequest {
  string refresh_token = 1;
}

message RefreshResponse {
  TokenPair tokens = 1;
}

message LogoutRequest {
  string refresh_token = 1;
}

message LogoutResponse {}

message GetAccountRequest {
  string user_id = 1;
}

message GetAccountResponse {
  string user_id = 1;
  string email = 2;
  string full_name = 3;
  google.protobuf.Timestamp created_at = 4;
}
```

`proto/user/v1/user.proto`

```proto
syntax = "proto3";

package user.v1;

import "google/protobuf/timestamp.proto";

option go_package = "github.com/homepage408/golang-microservices/gen/user/v1;userv1";

service UserService {
  // User diambil dari metadata x-user-id, bukan dari request.
  rpc GetMe(GetMeRequest) returns (GetMeResponse);
  // Internal: hanya untuk notification-service.
  rpc GetContact(GetContactRequest) returns (GetContactResponse);
}

message GetContactRequest {
  string user_id = 1;
}

message GetContactResponse {
  string email = 1;
  string full_name = 2;
}

message GetMeRequest {}

message GetMeResponse {
  string user_id = 1;
  string email = 2;
  string full_name = 3;
  google.protobuf.Timestamp created_at = 4;
}
```

`GetMe` sengaja tidak punya parameter `user_id`, sehingga pemanggil tidak bisa meminta data user lain dengan mengganti ID.

`proto/event/v1/event.proto`

```proto
syntax = "proto3";

package event.v1;

import "google/protobuf/timestamp.proto";

option go_package = "github.com/homepage408/golang-microservices/gen/event/v1;eventv1";

service EventService {
  rpc ListEvents(ListEventsRequest) returns (ListEventsResponse);
  rpc GetEvent(GetEventRequest) returns (GetEventResponse);
  // Semua RPC di bawah butuh role organizer dan hanya menjangkau event milik pemanggil.
  rpc ListMyEvents(ListMyEventsRequest) returns (ListMyEventsResponse);
  rpc CreateEvent(CreateEventRequest) returns (CreateEventResponse);
  rpc UpdateEvent(UpdateEventRequest) returns (UpdateEventResponse);
  rpc SetTicketTypes(SetTicketTypesRequest) returns (SetTicketTypesResponse);
  rpc PublishEvent(PublishEventRequest) returns (PublishEventResponse);
}

enum EventStatus {
  EVENT_STATUS_UNSPECIFIED = 0;
  EVENT_STATUS_DRAFT = 1;
  EVENT_STATUS_PUBLISHED = 2;
}

message Event {
  string id = 1;
  string title = 2;
  string description = 3;
  string venue = 4;
  string city = 5;
  google.protobuf.Timestamp starts_at = 6;
  google.protobuf.Timestamp ends_at = 7;
  EventStatus status = 8;
  repeated TicketType ticket_types = 9;
}

message TicketType {
  string id = 1;
  string name = 2;
  int64 price_amount = 3;
  string currency = 4;
  int32 quota = 5;
  google.protobuf.Timestamp sales_start_at = 6;
  google.protobuf.Timestamp sales_end_at = 7;
}

message ListEventsRequest {
  string query = 1;
  string city = 2;
  google.protobuf.Timestamp from = 3;
  int32 limit = 4;
  string cursor = 5;
}

message ListEventsResponse {
  repeated Event events = 1;
  string next_cursor = 2;
}

message GetEventRequest {
  string event_id = 1;
}

message GetEventResponse {
  Event event = 1;
}

message ListMyEventsRequest {
  int32 limit = 1;
  string cursor = 2;
}

message ListMyEventsResponse {
  repeated Event events = 1;
  string next_cursor = 2;
}

message CreateEventRequest {
  string title = 1;
  string description = 2;
  string venue = 3;
  string city = 4;
  google.protobuf.Timestamp starts_at = 5;
  google.protobuf.Timestamp ends_at = 6;
}

message CreateEventResponse {
  Event event = 1;
}

message UpdateEventRequest {
  string event_id = 1;
  optional string title = 2;
  optional string description = 3;
  optional string venue = 4;
  optional string city = 5;
  google.protobuf.Timestamp starts_at = 6;
  google.protobuf.Timestamp ends_at = 7;
}

message UpdateEventResponse {
  Event event = 1;
}

message SetTicketTypesRequest {
  message Item {
    string name = 1;
    int64 price_amount = 2;
    int32 quota = 3;
    google.protobuf.Timestamp sales_start_at = 4;
    google.protobuf.Timestamp sales_end_at = 5;
  }
  string event_id = 1;
  // Menggantikan seluruh jenis tiket. Hanya untuk event draft.
  repeated Item items = 2;
}

message SetTicketTypesResponse {
  Event event = 1;
}

message PublishEventRequest {
  string event_id = 1;
}

message PublishEventResponse {
  Event event = 1;
}
```

`proto/booking/v1/booking.proto`

```proto
syntax = "proto3";

package booking.v1;

import "google/protobuf/timestamp.proto";

option go_package = "github.com/homepage408/golang-microservices/gen/booking/v1;bookingv1";

service BookingService {
  rpc GetAvailability(GetAvailabilityRequest) returns (GetAvailabilityResponse);
  rpc CreateBooking(CreateBookingRequest) returns (CreateBookingResponse);
  rpc ListBookings(ListBookingsRequest) returns (ListBookingsResponse);
  rpc GetBooking(GetBookingRequest) returns (GetBookingResponse);
  rpc CancelBooking(CancelBookingRequest) returns (CancelBookingResponse);
  // Internal: hanya untuk payment-service.
  rpc GetPayableBooking(GetPayableBookingRequest) returns (GetPayableBookingResponse);
}

enum BookingStatus {
  BOOKING_STATUS_UNSPECIFIED = 0;
  BOOKING_STATUS_PENDING_PAYMENT = 1;
  BOOKING_STATUS_CONFIRMED = 2;
  BOOKING_STATUS_EXPIRED = 3;
  BOOKING_STATUS_CANCELLED = 4;
}

message Booking {
  string id = 1;
  string event_id = 2;
  string event_title = 3;
  BookingStatus status = 4;
  int64 total_amount = 5;
  string currency = 6;
  google.protobuf.Timestamp expires_at = 7;
  repeated BookingItem items = 8;
  repeated Ticket tickets = 9;
}

message BookingItem {
  string ticket_type_id = 1;
  string name = 2;
  int32 quantity = 3;
  int64 unit_price = 4;
}

message Ticket {
  string id = 1;
  string ticket_type_id = 2;
  string code = 3;
}

message GetAvailabilityRequest {
  string event_id = 1;
}

message GetAvailabilityResponse {
  message Item {
    string ticket_type_id = 1;
    int32 remaining = 2;
  }
  repeated Item items = 1;
}

message CreateBookingRequest {
  message Item {
    string ticket_type_id = 1;
    int32 quantity = 2;
  }
  string event_id = 1;
  repeated Item items = 2;
  string idempotency_key = 3;
}

message CreateBookingResponse {
  Booking booking = 1;
}

message ListBookingsRequest {
  int32 limit = 1;
  string cursor = 2;
}

message ListBookingsResponse {
  repeated Booking bookings = 1;
  string next_cursor = 2;
}

message GetBookingRequest {
  string booking_id = 1;
}

message GetBookingResponse {
  Booking booking = 1;
}

message CancelBookingRequest {
  string booking_id = 1;
}

message CancelBookingResponse {
  Booking booking = 1;
}

message GetPayableBookingRequest {
  string booking_id = 1;
}

message GetPayableBookingResponse {
  string booking_id = 1;
  int64 amount = 2;
  string currency = 3;
  google.protobuf.Timestamp expires_at = 4;
}
```

`proto/payment/v1/payment.proto`

```proto
syntax = "proto3";

package payment.v1;

import "google/protobuf/timestamp.proto";

option go_package = "github.com/homepage408/golang-microservices/gen/payment/v1;paymentv1";

service PaymentService {
  rpc CreatePayment(CreatePaymentRequest) returns (CreatePaymentResponse);
  rpc HandleWebhook(HandleWebhookRequest) returns (HandleWebhookResponse);
}

enum PaymentStatus {
  PAYMENT_STATUS_UNSPECIFIED = 0;
  PAYMENT_STATUS_PENDING = 1;
  PAYMENT_STATUS_SUCCEEDED = 2;
  PAYMENT_STATUS_FAILED = 3;
  PAYMENT_STATUS_EXPIRED = 4;
  PAYMENT_STATUS_REFUND_PENDING = 5;
  PAYMENT_STATUS_REFUNDED = 6;
  PAYMENT_STATUS_REVIEW_REQUIRED = 7;
}

message CreatePaymentRequest {
  string booking_id = 1;
}

message CreatePaymentResponse {
  string payment_id = 1;
  PaymentStatus status = 2;
  string checkout_url = 3;
  google.protobuf.Timestamp expires_at = 4;
}

message HandleWebhookRequest {
  string provider = 1;
  string timestamp = 2;
  string signature = 3;
  // Byte asli, karena tanda tangan dihitung dari isi mentah.
  bytes raw_body = 4;
}

message HandleWebhookResponse {}
```

notification-service tidak punya API; ia hanya membaca Kafka.

### 2.1 Metadata

| Key | Diisi oleh | Keterangan |
| :--- | :--- | :--- |
| `x-request-id` | Gateway | Diteruskan ke semua hop dan event |
| `x-user-id`, `x-user-role` | Gateway, setelah JWT valid | Nilai dari client selalu dibuang |
| `x-client-ip` | Gateway | Untuk log keamanan |

### 2.2 Timeout dan retry

| RPC | Timeout | Retry otomatis |
| :--- | :---: | :--- |
| `Register`, `Login` | 5 detik | Tidak |
| `Refresh` | 3 detik | **Tidak pernah**, karena percobaan kedua akan terbaca sebagai *reuse* |
| `Logout` | 3 detik | Tidak |
| `CreateBooking`, `CancelBooking` | 5 detik | Tidak; client boleh mengulang `CreateBooking` dengan `Idempotency-Key` yang sama |
| `CreatePayment` | 10 detik | Tidak, karena memanggil provider pembayaran |
| `HandleWebhook` | 5 detik | Tidak; provider yang mengirim ulang |
| RPC tulis `EventService` | 3 detik | Tidak |
| Semua RPC baca | 2 detik untuk semua percobaan | Maksimal 2 percobaan ulang, hanya untuk `UNAVAILABLE` |

### 2.3 Perubahan kontrak

Lint dengan `buf lint` dan cek kompatibilitas dengan `buf breaking` terhadap branch utama. Nomor field tidak boleh dipakai ulang. Perubahan yang merusak masuk ke paket `v2`.

## 3. Event Kafka

`proto/events/v1/user_events.proto`

```proto
syntax = "proto3";

package events.v1;

import "google/protobuf/timestamp.proto";

option go_package = "github.com/homepage408/golang-microservices/gen/events/v1;eventsv1";

message UserRegistered {
  string event_id = 1;
  google.protobuf.Timestamp occurred_at = 2;
  string user_id = 3;
  string email = 4;
  string full_name = 5;
}
```

`proto/events/v1/ticketing_events.proto`

```proto
syntax = "proto3";

package events.v1;

import "google/protobuf/timestamp.proto";

option go_package = "github.com/homepage408/golang-microservices/gen/events/v1;eventsv1";

message EventPublished {
  message TicketType {
    string ticket_type_id = 1;
    string name = 2;
    int64 price_amount = 3;
    string currency = 4;
    int32 quota = 5;
    google.protobuf.Timestamp sales_start_at = 6;
    google.protobuf.Timestamp sales_end_at = 7;
  }
  string event_id = 1;
  google.protobuf.Timestamp occurred_at = 2;
  // ID event konser, berbeda dari event_id milik pesan Kafka.
  string subject_event_id = 3;
  string title = 4;
  repeated TicketType ticket_types = 5;
}

message PaymentSucceeded {
  string event_id = 1;
  google.protobuf.Timestamp occurred_at = 2;
  string payment_id = 3;
  string booking_id = 4;
  int64 amount = 5;
  string currency = 6;
}

message BookingConfirmed {
  string event_id = 1;
  google.protobuf.Timestamp occurred_at = 2;
  string booking_id = 3;
  string user_id = 4;
  string event_title = 5;
  int32 ticket_count = 6;
  string payment_id = 7;
}

message BookingExpired {
  string event_id = 1;
  google.protobuf.Timestamp occurred_at = 2;
  string booking_id = 3;
  string user_id = 4;
  string event_title = 5;
}

message BookingPaymentRejected {
  string event_id = 1;
  google.protobuf.Timestamp occurred_at = 2;
  string booking_id = 3;
  string payment_id = 4;
}

message PaymentRefunded {
  string event_id = 1;
  google.protobuf.Timestamp occurred_at = 2;
  string payment_id = 3;
  string booking_id = 4;
  string user_id = 5;
  int64 amount = 6;
  string currency = 7;
}
```

### 3.1 Daftar topik

| Topik | Producer | Consumer | Key | Efek |
| :--- | :--- | :--- | :--- | :--- |
| `user.registered` | auth | user | `user_id` | Profil dibuat |
| `event.published` | event | booking | ID event | Stok disiapkan |
| `payment.succeeded` | payment | booking | `booking_id` | Pesanan dikonfirmasi, atau pembayaran ditolak |
| `booking.confirmed` | booking | notification, payment | `booking_id` | Email tiket; pembayaran ditandai selesai |
| `booking.expired` | booking | notification | `booking_id` | Email kedaluwarsa |
| `booking.payment_rejected` | booking | payment | `booking_id` | Refund dimulai |
| `payment.refunded` | payment | notification | `booking_id` | Email refund |

- Setiap consumer group punya DLQ sendiri, misalnya `payment-service.booking.confirmed.dlq`, sehingga pesan yang gagal di satu consumer tidak ikut diputar ulang ke consumer lain.
- Setiap consumer group juga punya topik `<group>.retry`, yang hanya dibaca group itu. Pesan DLQ diputar ulang lewat topik ini, lalu dihapus dari DLQ.
- Pesan DLQ membawa header `dlq_origin_topic`, `dlq_origin_partition`, `dlq_origin_offset`, `dlq_reason`, dan `dlq_failed_at`. Alasannya tidak pernah memuat isi pesan.
- Consumer group bernama `<service>.<topik>`, misalnya `booking-service.payment.succeeded`.
- Isi pesan berupa JSON hasil `protojson`: skemanya dijaga proto, tetapi tetap mudah dibaca saat debug.
- Header: `event_type`, `event_version`, `request_id`.
- Semua event ditulis lewat outbox.
- Kode tiket tidak pernah dikirim lewat Kafka atau email. Email hanya berisi tautan ke halaman pesanan.
