package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/SonyPradana/simpus-antrian-server/internal/model"
	"github.com/SonyPradana/simpus-antrian-server/internal/pcare"
	"github.com/SonyPradana/simpus-antrian-server/internal/repository"
)

const (
	HadirStatusSent           = "sent"
	HadirStatusRepaired       = "repaired"
	HadirStatusAlreadyPresent = "already_present"

	HadirPCareSynced        = "synced"
	HadirPCareAlreadySynced = "already_synced"
	HadirPCareDuplicate     = "duplicate"
	HadirPCareFailed        = "failed"
	HadirPCareUnknown       = "unknown"
	HadirPCareSkipped       = "skipped"
)

type HadirRequest struct {
	Kode    string `json:"kode"`
	VisitID int64  `json:"visit_id,omitempty"`
}

// Hadir marks a queue as present locally and then tries to send the PCare
// pendaftaran. The local write is never rolled back when PCare fails: callers
// receive HTTP 200 with a warning and a pcare status instead.
func (s *Service) Hadir(ctx context.Context, req HadirRequest) (model.HadirResult, error) {
	code := strings.TrimSpace(req.Kode)
	if code == "" {
		return model.HadirResult{}, fmt.Errorf("%w: kode is required", ErrInvalidInput)
	}
	if req.VisitID < 0 {
		return model.HadirResult{}, fmt.Errorf("%w: visit_id is invalid", ErrInvalidInput)
	}

	today, err := s.queue.ServerDate(ctx)
	if err != nil {
		return model.HadirResult{}, err
	}

	conn, err := s.db.Conn(ctx)
	if err != nil {
		return model.HadirResult{}, err
	}
	defer conn.Close()

	lockName := "apm:hadir:" + today + ":" + code
	if err := s.queue.AcquireLock(ctx, conn, lockName, s.cfg.QueueLockTimeout); err != nil {
		return model.HadirResult{}, fmt.Errorf("%w: %v", ErrHadirBusy, err)
	}
	defer s.releaseQueueLock(conn, lockName)

	queue, err := s.hadir.FindQueue(ctx, code)
	if errors.Is(err, repository.ErrNotFound) {
		return model.HadirResult{}, ErrHadirQueueNotFound
	}
	if err != nil {
		return model.HadirResult{}, err
	}

	patient, err := s.hadirPatient(ctx, queue.PatientID)
	if err != nil {
		return model.HadirResult{}, err
	}

	visitID, visitFound, err := s.hadir.FindVisit(ctx, queue.PatientID, queue.Poli, queue.Date, req.VisitID)
	if err != nil {
		return model.HadirResult{}, err
	}
	if req.VisitID > 0 && !visitFound {
		return model.HadirResult{}, ErrVisitNotFound
	}

	var existing *repository.BPJSRegistration
	if visitFound {
		row, ok, err := s.hadir.FindRegistrationByVisit(ctx, visitID)
		if err != nil {
			return model.HadirResult{}, err
		}
		if ok {
			existing = &row
		}
	}

	localBefore := strings.EqualFold(strings.TrimSpace(queue.Kehadiran), "Hadir")
	pcareBefore := existing != nil && registrationSynced(*existing)

	// Always run the combined update, even when local attendance is already
	// present. This repairs a partial state where only the Pendaftaran row was
	// marked as present in a previous attempt.
	affected, err := s.hadir.UpdateAttendance(ctx, code, queue.Poli, queue.Date)
	if err != nil {
		return model.HadirResult{}, fmt.Errorf("update kehadiran: %w", err)
	}
	if !localBefore && affected == 0 {
		return model.HadirResult{}, fmt.Errorf("attendance update changed no rows")
	}

	result := model.HadirResult{
		Local: model.HadirLocalResult{
			Updated:   !localBefore || affected > 0,
			Kehadiran: "Hadir",
		},
		Warnings: []string{},
		VisitID:  visitID,
	}

	if localBefore && pcareBefore {
		result.Status = HadirStatusAlreadyPresent
		result.PCare = model.HadirPCareResult{
			Status:  HadirPCareAlreadySynced,
			Message: registrationMessage(*existing),
		}
		return result, nil
	}

	payload, registration := buildHadirRegistration(queue, patient, existing, visitID)
	skipReason := s.hadirPCareSkipReason(registration, visitFound)
	switch {
	case pcareBefore:
		result.PCare = model.HadirPCareResult{
			Status:  HadirPCareAlreadySynced,
			Message: registrationMessage(*existing),
		}
	case skipReason != "":
		result.PCare = model.HadirPCareResult{
			Status:  HadirPCareSkipped,
			Message: skipReason,
		}
		result.Warnings = append(result.Warnings, skipReason)
	default:
		outcome, callErr := s.pcare.SubmitPendaftaran(ctx, payload)
		if callErr != nil {
			result.PCare = model.HadirPCareResult{
				Status:  HadirPCareSkipped,
				Message: callErr.Error(),
			}
			result.Warnings = append(result.Warnings, "PCare sync skipped: "+callErr.Error())
		} else {
			result.PCare = model.HadirPCareResult{
				Status:   hadirPCareStatus(outcome.Status),
				Attempts: outcome.Attempts,
				Message:  outcome.Message,
			}
			s.persistHadirPCare(ctx, code, payload, registration, outcome, &result)
		}
	}

	result.Status = hadirOverallStatus(localBefore, pcareBefore, result.PCare.Status)
	return result, nil
}

func (s *Service) hadirPatient(ctx context.Context, patientID string) (model.Patient, error) {
	patientID = strings.TrimSpace(patientID)
	if patientID == "" {
		return model.Patient{}, nil
	}
	patient, err := s.patient.FindByID(ctx, patientID)
	if errors.Is(err, repository.ErrNotFound) {
		return model.Patient{}, nil
	}
	return patient, err
}

func (s *Service) hadirPCareSkipReason(registration repository.BPJSRegistration, visitFound bool) string {
	switch {
	case !visitFound:
		return "today's visit was not found; PCare sync skipped"
	case !s.pcare.Enabled():
		return "PCare is disabled; PCare sync skipped"
	case strings.TrimSpace(s.cfg.PcareBaseURL) == "":
		return "PCARE_BASE_URL is empty; PCare sync skipped"
	case strings.TrimSpace(s.cfg.PcareKodeAplikasi) == "":
		return "PCARE_KODE_APLIKASI is empty; PCare sync skipped"
	case strings.TrimSpace(registration.NoKartu) == "":
		return "BPJS card number is empty; PCare sync skipped"
	case strings.TrimSpace(registration.KdProviderPeserta) == "":
		return "kdProviderPeserta is empty; PCare sync skipped"
	default:
		return ""
	}
}

func (s *Service) persistHadirPCare(ctx context.Context, code string, payload pcare.PendaftaranPayload, registration repository.BPJSRegistration, outcome pcare.PendaftaranOutcome, result *model.HadirResult) {
	now := time.Now().In(s.loc).Format("2006-01-02 15:04:05")
	registration.WSResponse = strings.TrimSpace(string(outcome.Envelope))
	if registration.WSResponse == "" {
		registration.WSResponse = syntheticPendaftaranEnvelope(outcome)
	}
	registration.LastTry = now
	registration.Sent = now
	registration.Synced = outcome.Status == pcare.PendaftaranStatusCreated ||
		outcome.Status == pcare.PendaftaranStatusDuplicate

	// Database writes are best effort and use a detached context so a client
	// disconnect or a PCare timeout does not discard the audit trail.
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()

	if err := s.hadir.SaveRegistration(writeCtx, registration); err != nil {
		result.Warnings = append(result.Warnings, "failed to save PCare status: "+err.Error())
		s.log.Warn("save hadir registration failed", "kode", code, "error", err)
	}

	data, err := json.Marshal(payload)
	if err != nil {
		data = nil
	}
	url := strings.TrimRight(s.cfg.PcareBaseURL, "/") + "/pendaftaran"
	if err := s.hadir.InsertLog(writeCtx, url, string(data), string(outcome.RawResponse)); err != nil {
		result.Warnings = append(result.Warnings, "failed to save PCare log: "+err.Error())
		s.log.Warn("save hadir log failed", "kode", code, "error", err)
	}

	message := strings.TrimSpace(outcome.Message)
	if message == "" {
		message = "PCare did not respond"
	}
	switch outcome.Status {
	case pcare.PendaftaranStatusFailed:
		result.Warnings = append(result.Warnings, "PCare sync failed: "+message)
	case pcare.PendaftaranStatusUnknown:
		result.Warnings = append(result.Warnings, "PCare sync status is unknown: "+message)
	}
}

func buildHadirRegistration(queue repository.HadirQueue, patient model.Patient, existing *repository.BPJSRegistration, visitID int64) (pcare.PendaftaranPayload, repository.BPJSRegistration) {
	row := repository.BPJSRegistration{
		VisitID:           visitID,
		KdProviderPeserta: strings.TrimSpace(queue.KdProviderPeserta),
		TglDaftar:         strings.TrimSpace(queue.Date),
		NoKartu:           firstNonEmptyString(strings.TrimSpace(patient.NoKartu), strings.TrimSpace(queue.NoKartu)),
		KdPoli:            firstNonEmptyString(strings.TrimSpace(queue.PoliHFIS), "001"),
		KunjSakit:         true,
		Sistole:           50,
		Diastole:          50,
		BeratBadan:        50,
		TinggiBadan:       50,
		RespRate:          50,
		LingkarPerut:      50,
		HeartRate:         50,
		RujukBalik:        0,
	}

	if existing != nil {
		row.ID = existing.ID
		if row.KdProviderPeserta == "" {
			row.KdProviderPeserta = strings.TrimSpace(existing.KdProviderPeserta)
		}
		row.NoKartu = firstNonEmptyString(strings.TrimSpace(existing.NoKartu), row.NoKartu)
		row.KdPoli = firstNonEmptyString(strings.TrimSpace(existing.KdPoli), row.KdPoli)
		row.TglDaftar = firstNonEmptyString(strings.TrimSpace(existing.TglDaftar), row.TglDaftar)
		row.Keluhan = existing.Keluhan
		row.Sistole = existing.Sistole
		row.Diastole = existing.Diastole
		row.BeratBadan = existing.BeratBadan
		row.TinggiBadan = existing.TinggiBadan
		row.RespRate = existing.RespRate
		row.LingkarPerut = existing.LingkarPerut
		row.HeartRate = existing.HeartRate
		row.RujukBalik = existing.RujukBalik
	}

	payload := pcare.PendaftaranPayload{
		KdProviderPeserta: row.KdProviderPeserta,
		TglDaftar:         pcareDate(row.TglDaftar),
		NoKartu:           row.NoKartu,
		KdPoli:            row.KdPoli,
		Keluhan:           row.Keluhan,
		KunjSakit:         true,
		Sistole:           row.Sistole,
		Diastole:          row.Diastole,
		BeratBadan:        row.BeratBadan,
		TinggiBadan:       row.TinggiBadan,
		RespRate:          row.RespRate,
		LingkarPerut:      row.LingkarPerut,
		HeartRate:         row.HeartRate,
		RujukBalik:        row.RujukBalik,
		KdTkp:             "10",
	}
	return payload, row
}

func hadirPCareStatus(status string) string {
	switch status {
	case pcare.PendaftaranStatusCreated:
		return HadirPCareSynced
	case pcare.PendaftaranStatusDuplicate:
		return HadirPCareDuplicate
	case pcare.PendaftaranStatusFailed:
		return HadirPCareFailed
	default:
		return HadirPCareUnknown
	}
}

func hadirOverallStatus(localBefore, pcareBefore bool, pcareStatus string) string {
	switch {
	case localBefore && pcareBefore:
		return HadirStatusAlreadyPresent
	case localBefore && (pcareStatus == HadirPCareSynced || pcareStatus == HadirPCareDuplicate):
		return HadirStatusRepaired
	case localBefore:
		return HadirStatusAlreadyPresent
	default:
		return HadirStatusSent
	}
}

func registrationSynced(row repository.BPJSRegistration) bool {
	if row.Deleted != 0 || !emptyOrZeroDateTime(row.DeletedAt) {
		return false
	}
	message := strings.ToLower(registrationMessage(row))
	switch {
	case message == "created":
		return true
	case strings.Contains(message, "sudah terdaftar"),
		strings.Contains(message, "telah terdaftar"),
		strings.Contains(message, "already registered"):
		return true
	default:
		return false
	}
}

func registrationMessage(row repository.BPJSRegistration) string {
	var envelope struct {
		MetaData struct {
			Message string `json:"message"`
		} `json:"metaData"`
	}
	if err := json.Unmarshal([]byte(row.WSResponse), &envelope); err != nil {
		return ""
	}
	return strings.TrimSpace(envelope.MetaData.Message)
}

func emptyOrZeroDateTime(value string) bool {
	value = strings.TrimSpace(value)
	return value == "" || value == "0000-00-00 00:00:00" || value == "0000-00-00"
}

func pcareDate(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	for _, layout := range []string{"2006-01-02", "2006-01-02 15:04:05"} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed.Format("02-01-2006")
		}
	}
	return value
}

func syntheticPendaftaranEnvelope(outcome pcare.PendaftaranOutcome) string {
	code := outcome.MetaCode
	if code == 0 {
		code = outcome.HTTPStatus
	}
	message := strings.TrimSpace(outcome.Message)
	if message == "" {
		message = "PCare did not respond"
	}
	encoded, err := json.Marshal(map[string]any{
		"metaData": map[string]any{
			"code":    code,
			"message": message,
		},
		"response": nil,
	})
	if err != nil {
		return ""
	}
	return string(encoded)
}

func firstNonEmptyString(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
