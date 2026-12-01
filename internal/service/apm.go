package service

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/SonyPradana/simpus-antrian-server/internal/model"
)

const (
	APMModeExistingActive      = "existing_active"
	APMModeExistingInactive    = "existing_inactive"
	APMModeExistingBPJSUnknown = "existing_bpjs_unknown"
	APMModeNew                 = "new"

	APMQueueModeRegistration = "registration"
	APMQueueModeBlank        = "blank"

	APMFallbackBlank = "blank"
)

type APMQueueRequest struct {
	Mode       string `json:"mode"`
	NIK        string `json:"nik,omitempty"`
	NoBPJS     string `json:"no_bpjs,omitempty"`
	BPJS       string `json:"bpjs,omitempty"`
	NoRM       string `json:"no_rm,omitempty"`
	PoliID     string `json:"poli_id"`
	DoctorCode string `json:"kode_dokter,omitempty"`
	PetugasID  string `json:"petugas_id,omitempty"`
	PoscheckID string `json:"poscheck_id,omitempty"`
	DryRun     bool   `json:"dry_run,omitempty"`
	PCare      *bool  `json:"pcare,omitempty"`
}

func (s *Service) APMOptions(ctx context.Context) (model.APMOptionsResult, error) {
	options, err := s.registration.ListOptions(ctx)
	if err != nil {
		return model.APMOptionsResult{}, err
	}
	poscheckID := pickPoscheckID(s.cfg.PoscheckID, options.JenisPuskesmas)
	return model.APMOptionsResult{
		Petugas:  options.Petugas,
		Poscheck: options.JenisPuskesmas,
		Terpilih: model.APMOptionSelection{
			PetugasID:  s.cfg.WorkerID,
			PoscheckID: poscheckID,
			Location:   pickLocationName(s.cfg.Location, poscheckID, options.JenisPuskesmas),
		},
	}, nil
}

func (s *Service) LookupAPM(ctx context.Context, req LookupRequest) (model.APMLookupResult, error) {
	nik, noBPJS, noRM, err := singleIdentifier(req.NIK, req.NoBPJS, req.BPJS, req.NoRM)
	if err != nil {
		return model.APMLookupResult{}, err
	}

	patient, err := s.resolvePatient(ctx, nik, noBPJS, noRM)
	if errors.Is(err, ErrPatientNotFound) {
		return model.APMLookupResult{
			Mode:     APMModeNew,
			Fallback: APMFallbackBlank,
			Reason:   "patient_not_found",
		}, nil
	}
	if err != nil {
		return model.APMLookupResult{}, err
	}

	verify := verifyPCare(req.PCare)
	status, statusErr := s.bpjsStatus(ctx, patient, nil, false, verify)
	if statusErr != nil {
		status = localBPJSStatus(patient, statusErr.Error())
	}

	mode, canRegister, fallback, reason := classifyAPMLookup(patient, status, statusErr, verify, s.cfg.PcareMode)
	return model.APMLookupResult{
		Mode:        mode,
		CanRegister: canRegister,
		Fallback:    fallback,
		Reason:      reason,
		Patient:     &patient,
		BPJS:        &status,
	}, nil
}

func (s *Service) TakeAPMQueue(ctx context.Context, req APMQueueRequest) (model.APMQueueResult, error) {
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	switch mode {
	case APMQueueModeRegistration:
		result, err := s.Register(ctx, RegisterRequest{
			NIK:        req.NIK,
			NoBPJS:     req.NoBPJS,
			BPJS:       req.BPJS,
			NoRM:       req.NoRM,
			PoliID:     req.PoliID,
			DoctorCode: req.DoctorCode,
			PetugasID:  req.PetugasID,
			PoscheckID: req.PoscheckID,
			DryRun:     req.DryRun,
			PCare:      req.PCare,
		})
		if err != nil {
			var already *AlreadyRegisteredError
			if errors.As(err, &already) {
				return apmResultFromRegistration(already.Result), err
			}
			return model.APMQueueResult{}, err
		}
		return apmResultFromRegistration(result), nil

	case APMQueueModeBlank:
		if strings.TrimSpace(req.NIK) != "" ||
			strings.TrimSpace(req.NoBPJS) != "" ||
			strings.TrimSpace(req.BPJS) != "" ||
			strings.TrimSpace(req.NoRM) != "" {
			return model.APMQueueResult{}, fmt.Errorf("%w: identitas tidak boleh diisi untuk mode blank", ErrInvalidInput)
		}
		if strings.TrimSpace(req.PetugasID) != "" {
			return model.APMQueueResult{}, fmt.Errorf("%w: petugas_id tidak dipakai untuk mode blank", ErrInvalidInput)
		}
		result, err := s.CreateNewQueue(ctx, QueueOnlyRequest{
			PoliID:     req.PoliID,
			DoctorCode: req.DoctorCode,
			PoscheckID: req.PoscheckID,
			DryRun:     req.DryRun,
		})
		if err != nil {
			return model.APMQueueResult{}, err
		}
		return model.APMQueueResult{
			Mode:              APMQueueModeBlank,
			NeedsRegistration: true,
			Poli:              result.Poli,
			Doctor:            result.Doctor,
			Queue:             result.Queue,
			PoscheckID:        result.PoscheckID,
			Location:          result.Location,
			DryRun:            result.DryRun,
		}, nil

	default:
		return model.APMQueueResult{}, fmt.Errorf("%w: mode harus registration atau blank", ErrInvalidInput)
	}
}

func classifyAPMLookup(patient model.Patient, status model.BPJSStatus, statusErr error, verify bool, pcareMode string) (string, bool, string, string) {
	if !patient.IsBPJS {
		return APMModeExistingActive, true, "", ""
	}

	if statusErr != nil {
		switch {
		case errors.Is(statusErr, ErrBPJSDOBMismatch):
			return APMModeExistingBPJSUnknown, false, APMFallbackBlank, "bpjs_dob_mismatch"
		case errors.Is(statusErr, ErrBPJSIncomplete):
			return APMModeExistingBPJSUnknown, false, APMFallbackBlank, "bpjs_incomplete"
		case errors.Is(statusErr, ErrPCareUnavailable):
			return APMModeExistingBPJSUnknown, false, APMFallbackBlank, "bpjs_unverified"
		default:
			return APMModeExistingBPJSUnknown, false, APMFallbackBlank, "bpjs_unverified"
		}
	}

	if len(digitsOnly(patient.NoKartu)) != 13 {
		return APMModeExistingBPJSUnknown, false, APMFallbackBlank, "bpjs_incomplete"
	}

	if status.Active != nil {
		if *status.Active {
			return APMModeExistingActive, true, "", ""
		}
		return APMModeExistingInactive, false, APMFallbackBlank, "bpjs_inactive"
	}

	if pcareMode == "strict" && verify {
		return APMModeExistingBPJSUnknown, false, APMFallbackBlank, "bpjs_unverified"
	}
	return APMModeExistingBPJSUnknown, true, "", "bpjs_unverified"
}

func apmResultFromRegistration(result model.RegistrationResult) model.APMQueueResult {
	patient := result.Patient
	bpjs := result.BPJS
	return model.APMQueueResult{
		Mode:              APMQueueModeRegistration,
		NeedsRegistration: false,
		Patient:           &patient,
		BPJS:              &bpjs,
		Poli:              result.Poli,
		Doctor:            result.Doctor,
		Queue:             result.Queue,
		PetugasID:         result.PetugasID,
		PoscheckID:        result.PoscheckID,
		Location:          result.Location,
		Faskes:            resolvedFaskesName(bpjs.ProviderName),
		VisitID:           result.VisitID,
		DryRun:            result.DryRun,
		Existing:          result.Existing,
	}
}

// pickPoscheckID mengembalikan ID poscheck kanonik dari daftar opsi. Config
// sering memakai "1" sementara tabel poschecks menyimpan "01"; mengembalikan
// bentuk kanonik membuat pilihan di client cocok dengan daftar poscheck.
func pickPoscheckID(configured string, options []model.RegistrationOption) string {
	configured = strings.TrimSpace(configured)
	for _, option := range options {
		if sameRegistrationOptionID(option.ID, configured) {
			return strings.TrimSpace(option.ID)
		}
	}
	return configured
}

// pickLocationName memilih nama lokasi yang jelas untuk /api/v1/apm/options.
// Konfigurasi eksplisit menang; kalau kosong, nama poscheck yang dipilih dipakai
// supaya respons tidak berisi lokasi kosong saat data poscheck tersedia.
func pickLocationName(configured, poscheckID string, options []model.RegistrationOption) string {
	if name := strings.TrimSpace(configured); name != "" {
		return name
	}
	for _, option := range options {
		if sameRegistrationOptionID(option.ID, poscheckID) {
			return strings.TrimSpace(option.Name)
		}
	}
	if len(options) == 1 {
		return strings.TrimSpace(options[0].Name)
	}
	return ""
}

// sameRegistrationOptionID compares IDs such as "1" and "01" as the same
// poscheck. SIMPUS installations store these IDs as zero-padded varchar values,
// while config files often use plain integers.
func sameRegistrationOptionID(a, b string) bool {
	a = strings.TrimSpace(a)
	b = strings.TrimSpace(b)
	if a == b {
		return true
	}
	ai, errA := strconv.Atoi(a)
	bi, errB := strconv.Atoi(b)
	return errA == nil && errB == nil && ai == bi
}

// resolvedFaskesName mengembalikan faskes BPJS yang benar-benar diberikan
// PCare. Kalau tidak ada, hasilnya kosong: lokasi pemeriksaan bukan faskes dan
// tidak boleh dipakai sebagai pengganti.
func resolvedFaskesName(providerName string) string {
	if usableProviderName(providerName) {
		return strings.TrimSpace(providerName)
	}
	return ""
}
