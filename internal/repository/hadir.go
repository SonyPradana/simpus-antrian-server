package repository

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// HadirQueue is the Pendaftaran row that identifies a queue code for today.
type HadirQueue struct {
	Code              string
	PatientID         string
	PatientName       string
	Poli              string
	Kehadiran         string
	FlagPanggil       string
	NoKartu           string
	KdProviderPeserta string
	PoliHFIS          string
	Date              string // YYYY-MM-DD
}

// BPJSRegistration mirrors the bpjs_registrations columns used by the legacy
// Hadir flow. Soft-delete columns are read but only cleared after a successful
// PCare send; they are owned by other SIMPUS/J-Care flows.
type BPJSRegistration struct {
	ID                int64
	VisitID           int64
	KdProviderPeserta string
	TglDaftar         string // YYYY-MM-DD
	NoKartu           string
	KdPoli            string
	Keluhan           string
	KunjSakit         bool
	Sistole           int
	Diastole          int
	BeratBadan        int
	TinggiBadan       int
	RespRate          int
	LingkarPerut      int
	HeartRate         int
	RujukBalik        int
	WSResponse        string
	LastTry           string
	Sent              string
	Deleted           int
	DeletedAt         string

	// Synced is not a column. It tells SaveRegistration whether the PCare
	// response confirms that the registration is live.
	Synced bool
}

type HadirRepository struct {
	db DBTX
}

func NewHadirRepository(db DBTX) *HadirRepository {
	return &HadirRepository{db: db}
}

func (r *HadirRepository) FindQueue(ctx context.Context, code string) (HadirQueue, error) {
	var queue HadirQueue
	err := r.db.QueryRowContext(ctx, `
SELECT
	COALESCE(Kode, ''),
	COALESCE(NoPasien, ''),
	COALESCE(NamaPasien, ''),
	COALESCE(Poli, ''),
	COALESCE(kehadiran, ''),
	COALESCE(flag_panggil, ''),
	COALESCE(NoKartu, ''),
	COALESCE(kdProviderPeserta, ''),
	COALESCE(polihfis, ''),
	COALESCE(DATE_FORMAT(TanggalFingger, '%Y-%m-%d'), '')
FROM finger_unit
WHERE Kode = ?
	AND UnitID = 'Pendaftaran'
	AND DATE(TanggalFingger) = CURDATE()
ORDER BY TanggalFingger DESC, NoIndex DESC
LIMIT 1`, code).Scan(
		&queue.Code,
		&queue.PatientID,
		&queue.PatientName,
		&queue.Poli,
		&queue.Kehadiran,
		&queue.FlagPanggil,
		&queue.NoKartu,
		&queue.KdProviderPeserta,
		&queue.PoliHFIS,
		&queue.Date,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return HadirQueue{}, ErrNotFound
	}
	return queue, err
}

// FindVisit resolves today's visit for a queue. An explicit visitID is
// verified against the patient and date; without one, the visit matching the
// queue's polyclinic is preferred, then the latest visit of the day.
func (r *HadirRepository) FindVisit(ctx context.Context, patientID, poliName, date string, visitID int64) (int64, bool, error) {
	patientID = strings.TrimSpace(patientID)
	if patientID == "" || strings.TrimSpace(date) == "" {
		return 0, false, nil
	}

	if visitID > 0 {
		return r.findVisitByID(ctx, visitID, patientID, date)
	}

	if poliName = strings.TrimSpace(poliName); poliName != "" {
		id, found, err := r.findVisitByPoli(ctx, patientID, poliName, date)
		if err != nil || found {
			return id, found, err
		}
	}
	return r.findLatestVisit(ctx, patientID, date)
}

func (r *HadirRepository) findVisitByID(ctx context.Context, visitID int64, patientID, date string) (int64, bool, error) {
	var id int64
	err := r.db.QueryRowContext(ctx, `
SELECT id
FROM visits
WHERE id = ?
	AND patient_id = ?
	AND DATE(tanggal) = ?
LIMIT 1`, visitID, patientID, date).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return id, true, nil
}

func (r *HadirRepository) findVisitByPoli(ctx context.Context, patientID, poliName, date string) (int64, bool, error) {
	var id int64
	err := r.db.QueryRowContext(ctx, `
SELECT v.id
FROM visits v
JOIN bpjs_polyclinics_puskesmas b
	ON v.unit_id = COALESCE(NULLIF(b.kdPoliAntrian, ''), LPAD(b.id, 2, '0'))
WHERE v.patient_id = ?
	AND DATE(v.tanggal) = ?
	AND b.nmPoli = ?
ORDER BY v.id DESC
LIMIT 1`, patientID, date, poliName).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return id, true, nil
}

func (r *HadirRepository) findLatestVisit(ctx context.Context, patientID, date string) (int64, bool, error) {
	var id int64
	err := r.db.QueryRowContext(ctx, `
SELECT id
FROM visits
WHERE patient_id = ?
	AND DATE(tanggal) = ?
ORDER BY id DESC
LIMIT 1`, patientID, date).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return id, true, nil
}

// UpdateAttendance is a single MyISAM-safe statement that marks both the
// Pendaftaran row and the polyclinic row as present.
func (r *HadirRepository) UpdateAttendance(ctx context.Context, code, poli, date string) (int64, error) {
	result, err := r.db.ExecContext(ctx, `
UPDATE finger_unit
SET flag_panggil = '1',
	kehadiran = 'Hadir'
WHERE Kode = ?
	AND (UnitID = 'Pendaftaran' OR UnitID = ?)
	AND DATE(TanggalFingger) = ?`, code, poli, date)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

const bpjsRegistrationSelect = `
SELECT
	id,
	COALESCE(visit_id, 0),
	COALESCE(kdProviderPeserta, ''),
	COALESCE(DATE_FORMAT(NULLIF(tglDaftar, '0000-00-00'), '%Y-%m-%d'), ''),
	COALESCE(noKartu, ''),
	COALESCE(kdPoli, ''),
	COALESCE(keluhan, ''),
	COALESCE(kunjSakit, 0),
	COALESCE(sistole, 0),
	COALESCE(diastole, 0),
	COALESCE(ROUND(beratBadan), 0),
	COALESCE(ROUND(tinggiBadan), 0),
	COALESCE(respRate, 0),
	COALESCE(lingkarPerut, 0),
	COALESCE(heartRate, 0),
	COALESCE(rujukBalik, 0),
	COALESCE(ws_response, ''),
	COALESCE(DATE_FORMAT(NULLIF(last_try, '0000-00-00 00:00:00'), '%Y-%m-%d %H:%i:%s'), ''),
	COALESCE(DATE_FORMAT(NULLIF(sent, '0000-00-00 00:00:00'), '%Y-%m-%d %H:%i:%s'), ''),
	COALESCE(deleted, 0),
	COALESCE(DATE_FORMAT(NULLIF(deleted_at, '0000-00-00 00:00:00'), '%Y-%m-%d %H:%i:%s'), '')
FROM bpjs_registrations
WHERE visit_id = ?
ORDER BY id DESC
LIMIT 1`

func (r *HadirRepository) FindRegistrationByVisit(ctx context.Context, visitID int64) (BPJSRegistration, bool, error) {
	var (
		row       BPJSRegistration
		kunjSakit int
	)
	err := r.db.QueryRowContext(ctx, bpjsRegistrationSelect, visitID).Scan(
		&row.ID,
		&row.VisitID,
		&row.KdProviderPeserta,
		&row.TglDaftar,
		&row.NoKartu,
		&row.KdPoli,
		&row.Keluhan,
		&kunjSakit,
		&row.Sistole,
		&row.Diastole,
		&row.BeratBadan,
		&row.TinggiBadan,
		&row.RespRate,
		&row.LingkarPerut,
		&row.HeartRate,
		&row.RujukBalik,
		&row.WSResponse,
		&row.LastTry,
		&row.Sent,
		&row.Deleted,
		&row.DeletedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return BPJSRegistration{}, false, nil
	}
	if err != nil {
		return BPJSRegistration{}, false, err
	}
	row.KunjSakit = kunjSakit == 1
	return row, true, nil
}

const bpjsRegistrationFields = `
visit_id = ?,
kdProviderPeserta = ?,
tglDaftar = ?,
noKartu = ?,
kdPoli = ?,
keluhan = ?,
kunjSakit = ?,
sistole = ?,
diastole = ?,
beratBadan = ?,
tinggiBadan = ?,
respRate = ?,
lingkarPerut = ?,
heartRate = ?,
rujukBalik = ?,
ws_response = ?,
last_try = ?,
sent = ?`

func registrationArgs(row BPJSRegistration) []any {
	return []any{
		row.VisitID,
		row.KdProviderPeserta,
		row.TglDaftar,
		row.NoKartu,
		row.KdPoli,
		row.Keluhan,
		row.KunjSakit,
		row.Sistole,
		row.Diastole,
		row.BeratBadan,
		row.TinggiBadan,
		row.RespRate,
		row.LingkarPerut,
		row.HeartRate,
		row.RujukBalik,
		row.WSResponse,
		row.LastTry,
		row.Sent,
	}
}

// SaveRegistration updates the existing visit row or inserts a new one. The
// ON DUPLICATE KEY clause keeps legacy installations working when the table
// has a different unique key (for example noKartu+kdPoli+tglDaftar).
func (r *HadirRepository) SaveRegistration(ctx context.Context, row BPJSRegistration) error {
	args := registrationArgs(row)

	if row.ID > 0 {
		query := "UPDATE bpjs_registrations SET " + bpjsRegistrationFields + ", sender = '4'"
		if row.Synced {
			query += ", deleted = '0', deleted_at = NULL"
		}
		query += " WHERE id = ?"
		_, err := r.db.ExecContext(ctx, query, append(args, row.ID)...)
		return err
	}

	query := `
INSERT INTO bpjs_registrations (
	visit_id, kdProviderPeserta, tglDaftar, noKartu, kdPoli, keluhan,
	kunjSakit, sistole, diastole, beratBadan, tinggiBadan, respRate,
	lingkarPerut, heartRate, rujukBalik, ws_response, last_try, sent, sender
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '4')
ON DUPLICATE KEY UPDATE ` + bpjsRegistrationFields + `, sender = '4'`
	if row.Synced {
		query += `, deleted = '0', deleted_at = NULL`
	}
	_, err := r.db.ExecContext(ctx, query, append(args, args...)...)
	return err
}

func (r *HadirRepository) InsertLog(ctx context.Context, url, data, response string) error {
	_, err := r.db.ExecContext(ctx, `
INSERT INTO bpjs_logs (user_id, url, data, method, response)
VALUES (0, ?, ?, 'post', ?)`, url, data, response)
	return err
}
