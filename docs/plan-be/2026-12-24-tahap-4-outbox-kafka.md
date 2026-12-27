# Tahap 4: Outbox dan Kafka

- **Tanggal**: 2026-12-24
- **Status**: Completed (2026-12-27)
- **Prasyarat**: Tahap 3
- **Semua tahap**: [README](README.md)

## 1. Tujuan dan cakupan

Event terkirim setidaknya sekali walau ada yang mati di tengah jalan, dan menerima event dua kali tidak menimbulkan efek ganda.

- **Termasuk**: `pkg/outbox`, `pkg/kafkax`, alur `user.registered`, job retensi.
- **Tidak termasuk**: Event selain `user.registered`.

Rancangan: [04 §4.3](../pre-coding/04-database.md#43-outbox-relay), [03 §6](../pre-coding/03-data-flow.md#6-kegagalan-di-consumer), [05 §3](../pre-coding/05-api-contract.md#3-event-kafka).

## 2. File

| File | Isi |
| :--- | :--- |
| `proto/events/v1/user_events.proto` | Kontrak `UserRegistered` |
| `pkg/outbox/relay.go` | Klaim dengan lease, publish, tandai |
| `pkg/kafkax/producer.go` | Producer sinkron idempoten |
| `pkg/kafkax/consumer.go` | Consumer group, retry, DLQ, commit manual |
| `pkg/kafkax/classify.go` | Membedakan error permanen, sementara, dan dependensi mati |
| `tools/dlq/` | Melihat dan memutar ulang pesan DLQ |
| `pkg/jobs/` | Menjalankan pekerjaan berkala dengan jitter dan shutdown rapi |
| `user-service/internal/delivery/consumer/` | Handler `user.registered` |

## 3. Langkah

- [x] **1. Producer.** `acks=all`, idempoten, versi protokol Kafka ditetapkan eksplisit.
- [x] **2. Relay.** Klaim → publish → tandai `published_at`. Berhenti dengan rapi: selesaikan batch yang sedang berjalan.
- [x] **3. Consumer.** Auto-commit dimatikan. Offset di-commit hanya setelah handler sukses atau pesan masuk DLQ.
- [x] **4. Klasifikasi error.** Lihat tabel di bawah.
- [x] **5. Handler profil.** `INSERT ... ON CONFLICT DO NOTHING`.
- [x] **6. Alat DLQ.** `make dlq-list` dan `make dlq-replay`. Pesan diputar ulang ke consumer group asalnya saja, bukan ke topik asal, supaya consumer lain tidak menerimanya lagi.
- [x] **7. Retensi.** Hapus per batch kecil. `refresh_tokens` dihapus per family.

## 4. Klasifikasi error consumer

| Jenis | Contoh | Tindakan |
| :--- | :--- | :--- |
| Permanen | JSON rusak, field wajib kosong | Langsung ke DLQ |
| Dependensi mati | Koneksi DB gagal, `UNAVAILABLE` | Coba terus dengan backoff, pesan ditahan |
| Lainnya | Deadlock, error tak dikenal | Maksimal 5 kali, lalu DLQ |

Pesan DLQ membawa topik, partisi, dan offset asal, serta alasan kegagalan. Isi alasan tidak boleh memuat data pribadi.

Selama menunggu, handler harus berhenti begitu context sesi consumer selesai. Kalau tidak, proses *rebalance* akan macet.

## Kasus uji

| Yang diuji | Jenis | Cara |
| :--- | :--- | :--- |
| Kafka mati saat register | Integrasi | Tetap 201, event terkirim setelah Kafka hidup |
| Relay mati di tengah | Integrasi | Hentikan setelah publish sebelum ditandai: event terkirim lagi, profil tetap satu |
| Dua relay | Integrasi | Tidak ada baris yang diklaim bersamaan |
| Payload rusak | Integrasi | Masuk DLQ, pesan berikutnya tetap diproses |
| DB mati | Integrasi | DLQ kosong, pesan diproses setelah DB hidup |
| DLQ gagal ditulis | Unit | Offset tidak di-commit |
| Putar ulang DLQ | Integrasi | Pesan diproses consumer asalnya; consumer group lain tidak menerimanya |
| Shutdown | Integrasi | Pesan yang sedang diproses selesai lalu di-commit |
| Retensi | Integrasi | Hanya data yang melewati batas yang terhapus |

## Selesai jika

- [x] Register menghasilkan baris di `user_profiles` tanpa memanggil `/users/me`
- [x] Baris outbox yang tertulis sejak Tahap 3 ikut terkirim

## Risiko

- **Semua tahap berikutnya bergantung pada dua paket ini.** Jangan lanjut jika salah satu kasus di atas belum stabil.
- **Test Kafka lambat dan bisa tidak stabil.** Pakai satu container untuk satu paket test, dan nama topik unik per test.

## Penyimpangan

- **Topik baru `<group>.retry`** per consumer group. `make dlq-replay` mengirim pesan ke sana, dan hanya group itu yang membacanya. Topiknya harus dibuat sebelum service jalan (`make up` atau `tools/topics`); tanpa topik itu consumer tidak mulai dan terus mencoba.
- **Pesan yang sudah diputar ulang dihapus dari DLQ**, jadi isi DLQ selalu yang belum ditangani.
- **Shutdown tidak memutus handler yang sedang berjalan**, tetapi membatasinya 10 detik. Yang langsung berhenti hanya jeda antar percobaan.
- **Timeout dianggap dependensi mati.** Akibatnya, pesan yang selalu melewati 10 detik akan menahan partisinya. Metrik consumer lag di Tahap 9 dibutuhkan untuk melihatnya.
- **Event outbox yang gagal dicoba lagi setelah 2, 4, 8, … detik**, maksimal 30, bukan selalu 30.
- **Urutan event dengan key yang sama tidak dijamin** saat ada percobaan ulang. Consumer di Tahap 6–8 harus memeriksa status lebih dulu, tidak mengandalkan urutan.
- **Nama topik dan consumer group** ada di `pkg/events`, dipakai bersama oleh service dan `tools/`.
