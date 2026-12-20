# Antrian API

A Go API and CLI for issuing queue numbers for patients in the SIMPUS database, including optional BPJS/PCare participant verification and blank/new-patient queue numbers.

This project recreates the APM Touch registration flow. It supports:

- existing-patient registration: create a `visits` row, create four `finger_unit` queue rows, and return the queue number plus patient/BPJS data
- blank/new-patient queue numbers (`empty`/`new`): create four blank `finger_unit` rows and one `finger_laporan` row, without creating a patient or visit

## Status

Implemented:

- Patient lookup by NIK, BPJS card number, or medical record number.
- Active polyclinic list.
- Today's doctor schedule lookup from MJKN data.
- Automatic doctor selection when a polyclinic has exactly one doctor.
- Duplicate registration check for the same patient, date, and unit.
- Global and per-polyclinic queue number calculation.
- Dry-run mode that does not write to the database.
- Calls to `SPapmsimpus` and `SPinsertFingerUnit`.
- Blank/new-patient queue numbers without patient or visit records.
- JSON registration settings at `<exe-dir>/config.json`.
- Registration options for the APM facade and the CLI.
- BPJS/PCare participant verification.
- Hadir synchronization: local `finger_unit` attendance update followed by PCare pendaftaran.
- REST API and CLI.
- APM facade for other applications under `/api/v1/apm/*`, protected by `x-api-key`.

Not implemented yet:

- SIAP online queue server integration.
- MJKN/BPJS Antrean Online integration (separate project).
- JWT authentication; the APM facade uses a static API key instead.
- Kiosk or web UI.
- Batch/scheduled queue ordering beyond the database advisory lock.

## Registration Flow

1. Resolve the patient by `nik`, `no_bpjs`, or `no_rm`.
2. Resolve the polyclinic from `bpjs_polyclinics_puskesmas`.
3. Resolve the doctor from `finger_mjkn_dokter` for the polyclinic and today's date.
4. Check whether the patient already has a `visits` row for the same polyclinic today.
5. Verify the patient with BPJS/PCare when the patient is a BPJS participant. A successful verification also supplies the BPJS provider code and name used for "Nama Faskes".
6. Calculate the queue number:
   - global number: maximum `finger_unit.NoUrut` for unit `Pendaftaran` today + 1
   - polyclinic number: maximum `finger_unit.NoUrut` for that polyclinic today + 1
   - queue code: polyclinic prefix plus the three-digit polyclinic number, for example `A001`
7. Call `SPapmsimpus`.
8. Call `SPinsertFingerUnit`.
9. Insert a `finger_laporan` row.

The queue calculation is intentionally based on the legacy tables, not on an application counter or cache.

### Patient age fields

`visits` does not store the date of birth parts. `umur` holds whole years,
`bulanlahir` the leftover months (0-11) and `harilahir` the leftover days
(0-30), so a 11 month old baby is `umur=0, bulanlahir=11, harilahir=5`. The
server derives them with a port of `Simpus::hitung_usia()`, and derives
`groupage_id` with a port of `Simpus::kelompok_umur()`, so SIMPUS renders the
age correctly. Writing the day and month of birth into those columns instead
makes SIMPUS show a wrong age for every infant.

## Blank and New-Patient Queue Numbers

`empty` and `new` are queue-only flows for patients who do not have (or do not want to provide) a SIMPUS identity yet. They produce the same shape as the legacy `A001`/`A002` rows:

- no patient lookup
- no `visits` row
- no `SPapmsimpus` call
- no BPJS/PCare call
- four `finger_unit` rows with blank patient fields
- one `finger_laporan` row: `Daftar`, `idpasien = NULL`, `poli_bpjs = '-'`, `test = 'OnSite'`

Both endpoints require `poli_id`; `kode_dokter` is required when more than one doctor is available. Capacity rules are the same as normal registration.

The advisory lock `GET_LOCK('apm:queue:<date>')` is acquired on a dedicated database connection and held through commit, so normal registration and queue-only requests cannot allocate the same number concurrently.

## Requirements

- Go 1.27 or newer.
- Access to the SIMPUS MariaDB/MySQL database.
- A local `.env` in the working directory (recommended) or equivalent environment variables.
- PCare credentials are optional. Without them, BPJS verification can be disabled globally or skipped per request.

## Configuration

Settings are resolved in this order:

1. environment variables
2. `config.json`
3. built-in defaults for generic settings

Registration IDs are site-specific and have no built-in defaults. `WORKER_ID`, `POSCHECK_ID`, `ACTION_ID`, `CONSIGNOR_ID`, and `GROUPVISIT_ID` must come from the environment or `config.json`; otherwise the server refuses to start.

The application looks for `config.json` next to `antrian.exe`. Use `CONFIG_FILE` to point to another path. When running with `go run`, it also falls back to `config.json` in the current directory. A local `.env` in the working directory is loaded for credentials and other settings; keep it uncommitted.

Example `config.json`:

```json
{
  "registrasi": {
    "petugas_id": "1",
    "jenis_pasien_id": "1",
    "jenis_puskesmas_id": "1",
    "jenis_tindakan_id": "1",
    "jenis_pengirim_id": "1",
    "jenis_kunjungan_id": "1"
  }
}
```

| JSON field | Used as | Meaning |
|---|---|---|
| `petugas_id` | `WORKER_ID` | Registration worker |
| `jenis_pasien_id` | `GROUPVISIT_ID` | `groupvisits.id` |
| `jenis_puskesmas_id` | `POSCHECK_ID` | `poschecks.id`; also determines `lokasi` |
| `jenis_tindakan_id` | `ACTION_ID` | `actions.id` |
| `jenis_pengirim_id` | `CONSIGNOR_ID` | `consignors.id` |
| `jenis_kunjungan_id` | `JENIS_KUNJUNGAN_ID` | `0` = Sehat, `1` = Sakit |

`jenis_kunjungan_id` is the global `sKunjSakit` value used by normal registration. The per-polyclinic `poliSakit` column is no longer used for `visits.kunj_sakit`.

The server also loads `.env` from the working directory when present; that file is the preferred local source and must never be committed. See `.env.example` and `config.example.json` for the full list.

Supported environment variables:

| Variable | Default | Description |
|---|---|---|
| `APP_ADDR` | `:8080` | HTTP listen address |
| `APP_TIMEZONE` | `Asia/Jakarta` | Application timezone |
| `APP_USER_AGENT` | `simpus-antrian` | User-Agent sent to PCare |
| `CONFIG_FILE` | `<exe-dir>/config.json` | Path to the JSON registration settings |
| `DB_DSN` | empty | MySQL DSN; overrides individual DB settings |
| `DB_HOST` | empty | Database host |
| `DB_PORT` | `3306` | Database port |
| `DB_USER` | empty | Database user |
| `DB_PASSWORD` | empty | Database password |
| `DB_NAME` | `simpus` | Database name |
| `PCARE_BASE_URL` | `https://new-apijkn.bpjs-kesehatan.go.id/pcare-rest` | PCare base URL |
| `PCARE_MODE` | `warn` | `off`, `warn`, or `strict` |
| `PCARE_KODE_APLIKASI` | empty | PCare `kdAplikasi` used in `X-Authorization`; required when PCare is active |
| `PCARE_USER_KEY` | empty | PCare `user_key`; overrides `healthcenters.user_key`, `finger_userkey`, and the legacy MJKN fallback |
| `PCARE_CACHE_TTL` | `10m` | PCare response cache duration |
| `APM_API_KEY` | empty | API key for `/api/v1/apm/*`; the facade is disabled when empty |
| `CORS_ALLOWED_ORIGIN` | empty | Allowed browser origin; when empty no CORS header is sent |
| `ALLOW_OVERQUOTA` | `false` | Allow queue numbers beyond doctor capacity |
| `HTTP_TIMEOUT` | `15s` | PCare request timeout per attempt |
| `QUEUE_LOCK_TIMEOUT` | `5s` | Maximum wait for the registration/hadir advisory lock |
| `LOCATION` | from `poschecks` | Examination location; overrides `jenis_puskesmas_id` lookup |
| `WORKER_ID` | **required** | Registration worker ID |
| `POSCHECK_ID` | **required** | Poscheck ID |
| `ACTION_ID` | **required** | Action ID |
| `CONSIGNOR_ID` | **required** | Consignor ID |
| `GROUPVISIT_ID` | **required** | Group visit ID |
| `JENIS_KUNJUNGAN_ID` | `1` | Global visit type: `0` Sehat, `1` Sakit |

PCare notes:

- Every PCare environment variable has a default except `PCARE_KODE_APLIKASI`, which must be set when PCare verification is enabled.
- `PCARE_KODE_APLIKASI` must match the `kdAplikasi` registered in J-Care. A wrong value (or a wrong `pcare_user`/`pcare_pass`) returns `401 UNAUTHORIZED, because username/ password PCare`. The `user_key` is not the cause of that message.
- Credentials are read from the SIMPUS database: `healthcenters` for consumer/PCare credentials. The PCare `user_key` is resolved in this order: `PCARE_USER_KEY`, `healthcenters.user_key` (when the column exists), `finger_userkey.keterangan`, then `finger_mjkn_userkey.userkey` as a legacy fallback. Prefer `PCARE_USER_KEY` or `finger_userkey` so the server does not depend on the MJKN table.
- `PCARE_MODE=warn` still creates the queue when PCare is unreachable, but rejects inactive participants and date-of-birth mismatches.
- `PCARE_MODE=strict` rejects the registration when verification fails.
- The request-level `pcare` option defaults to `true`. Set `"pcare": false` in the JSON body or `?pcare=false` in the query string to skip PCare for that request only.
- When PCare is skipped, the response uses local BPJS data and sets `"sumber": "local"` with `"pesan": "verifikasi BPJS dilewati"`. `namaprovider`/`kdProviderPeserta` stay empty because no provider was verified; the server does not guess from local tables.

### BPJS provider and "Nama Faskes"

During normal registration, the server resolves a faskes identity before calling `SPinsertFingerUnit`. The procedure writes the name to `finger_unit.namaprovider` and the code to `finger_unit.kdProviderPeserta`. SIMPUS displays `namaprovider` as **Nama Faskes**, while the Hadir flow requires `kdProviderPeserta`.

For `mode=registration` with a BPJS patient, PCare is the only source:

1. PCare participant `kdProviderPst.nmProvider` and `kdProviderPst.kdProvider`. In BPJS data the provider may be a puskesmas (`Lerep` / `11021402`) or a doctor's practice (`dr. Budi Laksono` / `1101U164`).
2. If PCare is skipped, unreachable, or does not return a usable provider, both fields are left empty (`""`). Registration still proceeds; the server does not guess from `healthcenters`, `poschecks`, or `LOCATION`.

The examination location (`poschecks.nama` or `LOCATION`) is **not** a BPJS faskes and is never written to `namaprovider`. It is only used for `lokasi` and the queue's location field.

This means `"pcare": false`, `PCARE_MODE=off`, a PCare outage, or a PCare response without a usable provider no longer guesses a faskes. The APM client will reject "Hadir" while the faskes is empty, so the visit must be synchronized from SIMPUS J-Care or registered again when PCare is reachable. `PCARE_MODE=strict` still rejects a failed verification.

The provider name returned by PCare may contain a leading space (for example `" Puskesmas Contoh"`). The server trims surrounding whitespace before storing it. Placeholder values `"Tidak Ada"` and `"lbl_namaprovider"` are treated as empty.

Non-BPJS (UMUM) registrations do not have a BPJS faskes: `namaprovider` and `kdProviderPeserta` stay empty and the queue keeps using `lokasi`. `mode=blank` also has no faskes because there is no patient yet.

The APM queue response includes `bpjs.nama_provider`/`bpjs.kode_provider` and a top-level `faskes` only when PCare supplies a BPJS provider. `faskes` is BPJS provider data, not the local puskesmas name; do not use it as the ticket header. The header is a local kiosk setting, and the LOKASI row uses `lokasi`. The `faskes` field is omitted for UMUM and blank queues.

#### Backfill legacy empty "Nama Faskes"

New registrations leave `namaprovider` empty when PCare is unavailable. Rows created during an outage, or before this behavior, may need a manual backfill once the correct faskes is known. Inspect them first:

```sql
SELECT NoIndex, NoPasien, NoKartu, TanggalFingger, UnitID
FROM finger_unit
WHERE COALESCE(NoKartu, '') <> ''
  AND COALESCE(TRIM(namaprovider), '') = ''
ORDER BY TanggalFingger DESC;
```

Back up `finger_unit` before updating. Many SIMPUS installations use MyISAM, so a failed update cannot be rolled back. If the provider code is present, fill from the facility master:

```sql
UPDATE finger_unit f
JOIN healthcenters h ON h.kode_bpjs = f.kdProviderPeserta
SET f.namaprovider = h.puskesmas
WHERE COALESCE(TRIM(f.namaprovider), '') = ''
  AND COALESCE(f.kdProviderPeserta, '') <> '';
```

For rows where both the code and name are empty, a single-facility installation can use its `healthcenters` row:

```sql
UPDATE finger_unit
SET namaprovider = (SELECT puskesmas FROM healthcenters LIMIT 1),
    kdProviderPeserta = (SELECT kode_bpjs FROM healthcenters LIMIT 1)
WHERE COALESCE(NoKartu, '') <> ''
  AND COALESCE(TRIM(namaprovider), '') = ''
  AND COALESCE(kdProviderPeserta, '') = '';
```

If the installation has multiple `healthcenters` rows or different provider names per poscheck, map the rows explicitly instead of using `LIMIT 1`. Do not delete the affected queue rows.

## Build and Run

From the project directory:

```bash
go mod tidy
go build -o build/antrian.exe ./cmd/antrian
```

For a release-style Windows binary (vet + tests, then `build/antrian.exe` plus `build/checksums.txt`):

```powershell
powershell -ExecutionPolicy Bypass -File scripts/build.ps1
```

Pass `-Version v0.1.0` to stamp a version and `-SkipTests` to skip vet/tests. Build artifacts stay in `build/` and are not committed.

Start the HTTP server:

```bash
./build/antrian.exe serve -addr :8080
```

Or run it without building:

```bash
go run ./cmd/antrian serve -addr :8080
```

Run the health check:

```bash
curl -sS http://localhost:8080/healthz
```

## Releases

Release notes live in [`CHANGELOG.md`](CHANGELOG.md).

Pushing a `v*` tag (for example `v0.2.0`) runs `.github/workflows/release.yml`. The workflow tests the code, builds `antrian.exe` for Windows amd64, packages it with `README.md`, `LICENSE`, `NOTICE`, `.env.example`, and `config.example.json`, then publishes `antrian-<tag>-windows-amd64.zip` plus `checksums.txt` on GitHub Releases. No repository secret is required. Local builds report `dev`; release builds carry the tag (see `antrian version` below).

## CLI

### Show version

```bash
./antrian version
```

Prints the build version. Release binaries print the tag (for example `v0.1.0`); local builds print `dev`.

### List polyclinics

```bash
./antrian poli
```

### List doctors

```bash
./antrian dokter -poli 01
```

When only one doctor is available, the response contains `"otomatis": true` and a `dipilih` object.

### Registration options

```bash
./antrian options
```

Returns the available workers, patient types, poschecks, actions, consignors, and visit types, plus the values currently selected in `config.json` and the resolved `lokasi`.

### Blank or new-patient queue number

Dry-run first:

```bash
./antrian empty -poli 01 -dokter 00001 -dry-run
./antrian new -poli 01 -dokter 00001 -dry-run
```

Create the queue number:

```bash
./antrian empty -poli 01 -dokter 00001
./antrian new -poli 01 -dokter 00001
```

`empty` and `new` have the same database behavior. `new` is intended for a new patient but still only creates a blank queue number; it does not create a patient record.

### Look up a patient

Send exactly one identifier: `-nik`, `-no-bpjs`, or `-no-rm`.

```bash
./antrian lookup -no-rm 000001
./antrian lookup -nik 0000000000000001
./antrian lookup -no-bpjs 0000000000001
./antrian lookup -no-rm 000001 -pcare=false
```

### Registration dry-run

Dry-run does not write to the database:

```bash
./antrian register -no-rm 000001 -poli 01 -dry-run
./antrian register -no-rm 000001 -poli 01 -dry-run -pcare=false
```

Select a doctor explicitly:

```bash
./antrian register -no-rm 000001 -poli 01 -dokter 00001 -dry-run
```

### Real registration

This command **writes to the production database**:

```bash
./antrian register -no-rm 000001 -poli 01
```

Do not run this without permission, a backup, and an understanding that the main tables use MyISAM, so transactional rollback is unavailable.

## REST API

Base URL: `http://localhost:8080`

Successful responses use this envelope:

```json
{ "data": {} }
```

Error responses use this envelope:

```json
{
  "error": {
    "code": "PATIENT_NOT_FOUND",
    "message": "pasien tidak ditemukan"
  }
}
```

All examples below use Bash-compatible `curl`. On Windows, run them in Git Bash or WSL, or use `curl.exe` with a JSON file and `--data-binary @file.json`.

### APM facade (`/api/v1/apm/*`)

This facade is intended for another application that needs to reproduce the APM Touch manual flow: lookup, choose a polyclinic, choose a doctor, take a queue number, then mark the queue as present (Hadir). All operations use today's date; there is no tomorrow booking.

Every request must include:

```http
X-API-Key: <APM_API_KEY>
```

If the key is missing or wrong, the response is `401 UNAUTHORIZED`. If `APM_API_KEY` is not configured, every `/api/v1/apm/*` request returns `503 APM_NOT_CONFIGURED`.

#### `GET /api/v1/apm/options`

Returns active registration workers and available poscheck/location options:

```bash
curl -sS http://localhost:8080/api/v1/apm/options \
  -H "X-API-Key: $APM_API_KEY"
```

```json
{
  "data": {
    "petugas": [{ "id": "1", "nama": "..." }],
    "poscheck": [{ "id": "1", "nama": "Puskesmas Contoh" }],
    "terpilih": {
      "petugas_id": "1",
      "poscheck_id": "1",
      "lokasi": "Puskesmas Contoh"
    }
  }
}
```

`terpilih` shows the server defaults. Use `petugas_id` and `poscheck_id` from this response in the queue request.

#### `POST /api/v1/apm/lookup`

```bash
curl -sS -X POST http://localhost:8080/api/v1/apm/lookup \
  -H 'Content-Type: application/json' \
  -H "X-API-Key: $APM_API_KEY" \
  -d '{"no_rm":"000001"}'
```

Send exactly one of `nik`, `no_bpjs`/`bpjs`, or `no_rm`. The response is always `200` when the request is valid, including when the patient is not found.

```json
{
  "data": {
    "mode": "existing_active",
    "can_register": true,
    "patient": { "...": "..." },
    "bpjs": { "...": "..." }
  }
}
```

Modes:

- `existing_active`: non-BPJS or BPJS active; use `mode: "registration"`.
- `existing_inactive`: BPJS inactive; use `mode: "blank"`.
- `existing_bpjs_unknown`: BPJS status cannot be verified; `can_register` follows `PCARE_MODE`.
- `new`: patient not found; use `mode: "blank"`.

#### `GET /api/v1/apm/poli` and `GET /api/v1/apm/dokter?poli_id=05`

`poli` returns active polyclinics. `dokter` returns today's schedule for the selected polyclinic and sets `otomatis: true` plus `dipilih` when only one doctor is available.

#### `POST /api/v1/apm/queue`

For an active patient, use full registration:

```bash
curl -sS -X POST http://localhost:8080/api/v1/apm/queue \
  -H 'Content-Type: application/json' \
  -H "X-API-Key: $APM_API_KEY" \
  -d '{"mode":"registration","no_rm":"000001","poli_id":"01","kode_dokter":"00001","petugas_id":"1","poscheck_id":"1","dry_run":true}'
```

For a new or inactive patient, use a blank queue:

```bash
curl -sS -X POST http://localhost:8080/api/v1/apm/queue \
  -H 'Content-Type: application/json' \
  -H "X-API-Key: $APM_API_KEY" \
  -d '{"mode":"blank","poli_id":"01","kode_dokter":"00001","poscheck_id":"1","dry_run":true}'
```

Fields:

| Field | Required | Description |
|---|---|---|
| `mode` | yes | `registration` or `blank` |
| `nik` / `no_bpjs` / `no_rm` | for registration | Exactly one identifier |
| `poli_id` | yes | Polyclinic ID |
| `kode_dokter` | no | Required when more than one doctor is available |
| `petugas_id` | no | Active registration worker; defaults to server config. Rejected for `blank` |
| `poscheck_id` | no | Location ID from `/api/v1/apm/options`; defaults to server config |
| `dry_run` | no | Preview only |
| `pcare` | no | BPJS verification; defaults to `true`. When PCare supplies a provider, also fills `bpjs.kode_provider`/`bpjs.nama_provider`; when it does not, both stay empty |

##### Patient, location, and faskes sources

The queue response exposes fields from different sources. They are not interchangeable:

| Field | Source | Notes |
|---|---|---|
| `patient.alamat` | `patients.alamat` | The patient's domicile address. It is always present for `mode: "registration"` because the JSON tag has no `omitempty`; the value is `""` when the column is empty. It is never taken from PCare/BPJS. |
| `patient.jenis_pasien` | `typepatients.jenis` through `patients.typepatient_id` | The local patient type, sent verbatim without normalization, for example `"BPJS NON PBI FASKES LUAR"`. It is not `visits.typepatient_id` and not `bpjs.jenis_peserta`. The JSON tag uses `omitempty`, so it is omitted only when `patients.typepatient_id` is empty or does not match a `typepatients` row, or when `typepatients.jenis` is empty. A registered patient with a valid typepatient always has this field. |
| `lokasi` | `poschecks.nama` for the effective `poscheck_id` | The examination location (`Puskesmas Induk`, `PKD ...`, `PUSTU ...`). A request-level `poscheck_id` is resolved directly from `poschecks`; otherwise the server default is used. `LOCATION` can override the configured default. This is never a BPJS faskes. |
| `faskes` | `bpjs.nama_provider` (PCare `kdProviderPst.nmProvider`) | The BPJS faskes from a successful PCare verification. It may be a puskesmas or a doctor's practice, and it is omitted for UMUM, blank queues, and PCare skip/failure. **It is not the local puskesmas name. Do not use it as the ticket header.** The header comes from the kiosk's local config; the LOKASI row uses `lokasi`. |

`mode: "blank"` rejects patient identifiers and `petugas_id`. It creates only blank `finger_unit` rows and one `finger_laporan` row; it does not create a patient, visit, or PCare call. The ticket data contains only the queue code, `tanggal`, `waktu`, polyclinic, doctor, and location. Patient identity is captured later at the registration desk.

Request overrides take precedence over server config. The location is always derived from `poscheck_id`; the API does not accept free-text location.

Response status is `201` for a real queue and `200` for a dry-run. HTTP status and error codes are listed below. The response includes `petugas_id`, `poscheck_id`, `lokasi`, and the resolved `faskes` name when available; see [Patient, location, and faskes sources](#patient-location-and-faskes-sources) for the exact source of each field. `antrian.waktu` uses `YYYY-MM-DD HH:MM:SS`, including seconds; it is not RFC3339.

```json
{
  "data": {
    "mode": "registration",
    "needs_registration": false,
    "patient": {
      "no_rm": "000001",
      "nama": "Pasien Contoh",
      "alamat": "Jl. Contoh No. 1, Desa Contoh",
      "jenis_pasien": "BPJS NON PBI FASKES LUAR",
      "is_bpjs": true
    },
    "bpjs": {
      "kode_provider": "11021402",
      "nama_provider": "Lerep"
    },
    "antrian": {
      "kode": "A001",
      "tanggal": "2026-12-01",
      "waktu": "2026-12-01 09:05:07"
    },
    "lokasi": "PKD LEREP",
    "faskes": "Lerep",
    "dry_run": false
  }
}
```

#### `POST /api/v1/apm/hadir`

Marks a queue as present. The server updates `finger_unit` locally first, then synchronizes the visit to PCare `pendaftaran`. A PCare failure never undoes local attendance: the response stays `200` with `pcare.status` and `warnings`.

```bash
curl -sS -X POST http://localhost:8080/api/v1/apm/hadir \
  -H 'Content-Type: application/json' \
  -H "X-API-Key: $APM_API_KEY" \
  -d '{"kode":"A001"}'
```

| Field | Required | Description |
|---|---|---|
| `kode` | yes | Queue code for today, for example `A001` |
| `visit_id` | no | Optional guard. When set, it must belong to the queue patient and today; otherwise the request fails with `VISIT_NOT_FOUND` |

The server resolves the patient, today's visit, polyclinic, BPJS card number, and `kdProviderPeserta` from the local tables. It does not accept those values from the request.

Flow:

1. Acquire `GET_LOCK('apm:hadir:<date>:<kode>')` on a dedicated connection.
2. Resolve the `Pendaftaran` row for the code and today.
3. Resolve today's visit for the queue patient, preferring the visit that matches the queue polyclinic. An explicit `visit_id` is verified instead.
4. Update both `finger_unit` rows in one statement: `flag_panggil='1'`, `kehadiran='Hadir'` for `UnitID='Pendaftaran'` and the queue polyclinic.
5. Reuse or create the `bpjs_registrations` row, then POST PCare `pendaftaran`.
6. Store `bpjs_registrations` and `bpjs_logs` as best effort, even when PCare fails.

```json
{
  "data": {
    "status": "sent",
    "local": {
      "updated": true,
      "kehadiran": "Hadir"
    },
    "pcare": {
      "status": "synced",
      "attempts": 1,
      "message": "CREATED"
    },
    "warnings": [],
    "visit_id": 123
  }
}
```

Overall `status`:

- `sent`: this request updated local attendance. PCare may be `synced`, `duplicate`, `failed`, `unknown`, or `skipped`.
- `repaired`: local attendance was already present, and PCare was missing or failed before this request and is now `synced` or `duplicate`.
- `already_present`: local and PCare were already synced, or local was already present and PCare still failed.

`pcare.status`:

- `synced`: PCare accepted the registration (`metaData.code` 200/201).
- `already_synced`: `bpjs_registrations` already confirmed the visit and no PCare call was made.
- `duplicate`: PCare answered 412/409 with "sudah terdaftar" or an equivalent message.
- `failed`: PCare rejected the request or remained unavailable after retries.
- `unknown`: the connection failed or timed out, so PCare may or may not have accepted the registration.
- `skipped`: PCare was not called because there is no today's visit, PCare is disabled, configuration is incomplete, or the card/provider number is empty.

`pcare.attempts` is `0` for `already_synced` and `skipped`, and `1` or `2` otherwise. The client retries once after 300 ms on transport/timeout errors, HTTP 5xx, and `metaData.code >= 500`. Other 4xx responses are not retried.

A successful local update is never rolled back. If PCare fails, the response contains a warning such as `PCare sync failed: ...` and the visit can be repaired by calling the same endpoint again.

Database notes:

- The local update is a single MyISAM-safe statement. The main tables use MyISAM, so there is no transaction that can roll back both local attendance and PCare state.
- `bpjs_registrations` keeps the legacy `sender='4'` value. `ws_response` stores the PCare envelope with the encrypted `response` field decrypted when possible, so the legacy UI can still read it.
- A `synced` or `duplicate` response clears `deleted`/`deleted_at` on the registration row, because the registration is live in PCare.
- `bpjs_logs` stores the request payload and the raw PCare response with `user_id=0`, matching the legacy flow.

Timeouts: each PCare attempt uses `HTTP_TIMEOUT` (default `15s`). The Hadir route allows `45s`, and the HTTP server `WriteTimeout` is `60s`.

### `GET /healthz`

```bash
curl -sS http://localhost:8080/healthz
```

Response:

```json
{ "status": "ok" }
```

### HTTP status and error codes

- `201` registration created
- `200` request succeeded, including dry-run and Hadir with PCare warnings
- `400` invalid input or doctor not selected
- `404` patient, polyclinic, doctor, petugas, poscheck, queue, or visit not found
- `409` patient already registered today
- `422` quota exceeded or invalid BPJS data
- `502` PCare failed in strict mode
- `503` queue or Hadir lock busy; retry later
- `500` internal error

Error codes:

`INVALID_INPUT`, `IDENTIFIER_MISMATCH`, `PATIENT_NOT_FOUND`, `POLI_NOT_FOUND`, `DOCTOR_NOT_FOUND`, `DOCTOR_REQUIRED`, `PETUGAS_NOT_FOUND`, `POSCHECK_NOT_FOUND`, `QUOTA_EXCEEDED`, `BPJS_INCOMPLETE`, `BPJS_POLI_MISSING`, `BPJS_INACTIVE`, `BPJS_DOB_MISMATCH`, `PCARE_UNAVAILABLE`, `QUEUE_BUSY`, `HADIR_BUSY`, `HADIR_NOT_FOUND`, `VISIT_NOT_FOUND`, `ALREADY_REGISTERED`, `INTERNAL_ERROR`.

## Safe Testing

The following commands do not write data:

```bash
./antrian poli
./antrian dokter -poli 01
./antrian options
./antrian lookup -no-rm 000001
./antrian register -no-rm 000001 -poli 01 -dry-run
./antrian empty -poli 01 -dokter 00001 -dry-run
./antrian new -poli 01 -dokter 00001 -dry-run
```

For HTTP testing, start the server in one terminal and run the read-only endpoints plus a dry-run registration in another.

If a polyclinic is already full, dry-run returns `QUOTA_EXCEEDED` before any write. Use a polyclinic that still has remaining capacity.

## Project Layout

```text
cmd/antrian/          CLI and HTTP entrypoint
internal/config/      environment, .env, and config.json loading
internal/db/          database connection
internal/model/       response models
internal/repository/  patient, polyclinic, doctor, registration options, queue, Hadir, and stored procedure queries
internal/pcare/       PCare client, participant verification, pendaftaran, signature, AES, LZString
internal/service/     registration, queue-only, and Hadir flows
internal/httpapi/     REST handlers
config.json            registration settings next to the executable
CHANGELOG.md           release notes
```

## Warnings

- The production database uses MyISAM for the main tables. Transactions cannot be rolled back.
- A real registration changes visit and queue data. Only run it in a test environment or after explicit approval.
- A real Hadir call updates `finger_unit`, writes `bpjs_registrations`/`bpjs_logs`, and sends the visit to PCare. It does not print a ticket.
- Real `empty`/`new` calls write four `finger_unit` rows and one `finger_laporan` row even though no patient or visit is created.
- Compensation logic is best effort and does not replace a backup.
- Patient data is sensitive. Do not expose this API on an open network without authentication. Every `/api/v1/apm/*` request requires the `x-api-key` header.

## License

Copyright 2026 Sony Pradana.

Licensed under the Apache License, Version 2.0. See [LICENSE](LICENSE) for the full text and [NOTICE](NOTICE) for attribution.

Security reports go through the private advisory flow described in [SECURITY.md](SECURITY.md).

