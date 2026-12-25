# Changelog

All notable changes to this project are documented in this file. The format is
based on Keep a Changelog, and this project adheres to Semantic Versioning.

## [Unreleased]

## [v0.2.2] - 2026-12-25

### Fixed

- Round decimal `beratBadan` and `tinggiBadan` values in SQL so Hadir can read
  visits written with fractional vitals.
- Reject queue codes longer than `finger_unit.Kode` instead of writing a
  truncated value and leaving orphan queue rows.
- Send `NULL` for non-BPJS `ppk_cocok`, `1` when the PCare provider matches
  `healthcenters.kode_bpjs`, and `0` otherwise, matching the SPapmsimpus
  contract.

### Security

- Bound concurrent `/readyz` pings.
- Bound LZString response decompression and participant cache size.
- Pin GitHub Actions to commit SHAs.

### Documentation

- Document the exact sources of `patient.alamat`, `patient.jenis_pasien`,
  `lokasi`, and `faskes` in the APM queue response, including when
  `jenis_pasien` can be omitted and why `faskes` must not be used as the
  local puskesmas header.

### Tests

- Lock `patient.alamat` and `patient.jenis_pasien` serialization and keep
  `lokasi` independent from the BPJS `faskes` in the APM queue result.

## [v0.2.1] - 2026-12-18

### Fixed

- Registration wrote the day and month of birth into `visits.harilahir` and
  `visits.bulanlahir`, but SIMPUS stores the *remaining* age there (`umur` =
  years, `bulanlahir` = leftover months, `harilahir` = leftover days). Every
  infant registered through the APM therefore showed a wrong age in SIMPUS, for
  example "0 Thn 1 Bln 9 Hr" instead of "0 Thn 11 Bln 5 Hr". Both columns are
  now derived with a faithful port of `Simpus::hitung_usia()`.
- `groupage_id` was computed from an elapsed-day count that mixed a UTC date of
  birth with a WIB visit date, which lost a day and kept 31 day old babies in
  the 8-30 day band. It now follows `Simpus::kelompok_umur()`.

## [v0.2.0] - 2026-12-09

### Added

- `POST /api/v1/apm/hadir`, protected by `x-api-key`: ports the legacy Hadir
  flow by updating `finger_unit` attendance locally first, then syncing the
  visit to PCare pendaftaran.
- One automatic PCare retry on timeout, HTTP 5xx, or `metaData.code >= 500`.
- Per-code advisory lock (`apm:hadir:<date>:<kode>`) and an optional `visit_id`
  guard to prevent double attendance.
- Overall `status` (`sent`, `repaired`, `already_present`) with `local`, `pcare`
  (`synced`, `already_synced`, `duplicate`, `failed`, `unknown`, `skipped`),
  `pcare.attempts`, and `warnings` in the response.

### Changed

- `bpjs_registrations` and `bpjs_logs` rows stay writable by the legacy PHP
  flow (`sender = '4'`, `ws_response` keeps the PCare envelope).
- Hadir route capped at 45s, PCare per-attempt timeout 15s, and server
  `WriteTimeout` raised to 60s so a slow PCare call cannot drop the connection
  after local attendance already succeeded.

### Documentation

- README documents the Hadir contract, status mapping, database requirements,
  timeouts, and `QUEUE_LOCK_TIMEOUT`; `.env.example` gains the new variables.

## [v0.1.2] - 2026-12-02

- Resolve BPJS faskes from PCare only, empty on failure.
- Add `PCARE_USER_KEY` support.
- Map poli unit id through `kdPoliAntrian` (fixes empty unit for klaster 2 anak).
- Resilience improvements for database access.

## [v0.1.0] - 2026-11-01

- Initial release.
