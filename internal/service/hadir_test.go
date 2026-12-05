package service

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/SonyPradana/simpus-antrian-server/internal/model"
	"github.com/SonyPradana/simpus-antrian-server/internal/pcare"
	"github.com/SonyPradana/simpus-antrian-server/internal/repository"
)

func TestRegistrationSynced(t *testing.T) {
	tests := []struct {
		name      string
		response  string
		deleted   int
		deletedAt string
		want      bool
	}{
		{
			name:     "created",
			response: `{"metaData":{"code":201,"message":"CREATED"}}`,
			want:     true,
		},
		{
			name:     "created with different case",
			response: `{"metaData":{"code":201,"message":"created"}}`,
			want:     true,
		},
		{
			name:     "created but soft deleted",
			response: `{"metaData":{"code":201,"message":"CREATED"}}`,
			deleted:  1,
			want:     false,
		},
		{
			name:      "created but deleted at is set",
			response:  `{"metaData":{"code":201,"message":"CREATED"}}`,
			deletedAt: "2026-12-05 10:00:00",
			want:      false,
		},
		{
			name:     "duplicate means PCare already has it",
			response: `{"metaData":{"code":412,"message":"Peserta sudah terdaftar"}}`,
			want:     true,
		},
		{
			name:     "failed response is not synced",
			response: `{"metaData":{"code":500,"message":"internal"}}`,
			want:     false,
		},
		{
			name:     "empty response is not synced",
			response: "",
			want:     false,
		},
		{
			name:     "invalid json is not synced",
			response: "{",
			want:     false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			row := repository.BPJSRegistration{
				WSResponse: tt.response,
				Deleted:    tt.deleted,
				DeletedAt:  tt.deletedAt,
			}
			if got := registrationSynced(row); got != tt.want {
				t.Fatalf("registrationSynced() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestHadirOverallStatus(t *testing.T) {
	tests := []struct {
		name        string
		localBefore bool
		pcareBefore bool
		pcareStatus string
		want        string
	}{
		{
			name:        "both already present",
			localBefore: true,
			pcareBefore: true,
			pcareStatus: HadirPCareAlreadySynced,
			want:        HadirStatusAlreadyPresent,
		},
		{
			name:        "local present and pcare repaired",
			localBefore: true,
			pcareStatus: HadirPCareSynced,
			want:        HadirStatusRepaired,
		},
		{
			name:        "local present and pcare duplicate",
			localBefore: true,
			pcareStatus: HadirPCareDuplicate,
			want:        HadirStatusRepaired,
		},
		{
			name:        "local present but pcare failed",
			localBefore: true,
			pcareStatus: HadirPCareFailed,
			want:        HadirStatusAlreadyPresent,
		},
		{
			name:        "local sent and pcare synced",
			pcareStatus: HadirPCareSynced,
			want:        HadirStatusSent,
		},
		{
			name:        "local sent and pcare skipped",
			pcareStatus: HadirPCareSkipped,
			want:        HadirStatusSent,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := hadirOverallStatus(tt.localBefore, tt.pcareBefore, tt.pcareStatus); got != tt.want {
				t.Fatalf("hadirOverallStatus() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestBuildHadirRegistrationDefaults(t *testing.T) {
	queue := repository.HadirQueue{
		KdProviderPeserta: "1101U164",
		Date:              "2026-12-05",
		PoliHFIS:          "001",
		NoKartu:           "queue-card",
	}
	patient := model.Patient{NoKartu: "patient-card"}

	payload, row := buildHadirRegistration(queue, patient, nil, 42)

	if payload.KdProviderPeserta != "1101U164" {
		t.Fatalf("kdProviderPeserta = %q", payload.KdProviderPeserta)
	}
	if payload.TglDaftar != "05-12-2026" {
		t.Fatalf("tglDaftar = %q, want 05-12-2026", payload.TglDaftar)
	}
	if payload.NoKartu != "patient-card" {
		t.Fatalf("noKartu = %q, want patient-card", payload.NoKartu)
	}
	if payload.KdPoli != "001" {
		t.Fatalf("kdPoli = %q, want 001", payload.KdPoli)
	}
	if !payload.KunjSakit || payload.KdTkp != "10" {
		t.Fatalf("unexpected flags: kunjSakit=%v kdTkp=%q", payload.KunjSakit, payload.KdTkp)
	}
	if payload.Sistole != 50 || payload.Diastole != 50 || payload.BeratBadan != 50 ||
		payload.TinggiBadan != 50 || payload.RespRate != 50 ||
		payload.LingkarPerut != 50 || payload.HeartRate != 50 || payload.RujukBalik != 0 {
		t.Fatalf("unexpected default vitals: %+v", payload)
	}
	if row.VisitID != 42 || row.TglDaftar != "2026-12-05" {
		t.Fatalf("unexpected registration row: %+v", row)
	}
}

func TestBuildHadirRegistrationUsesExisting(t *testing.T) {
	queue := repository.HadirQueue{
		KdProviderPeserta: "queue-provider",
		Date:              "2026-12-05",
		PoliHFIS:          "001",
	}
	existing := &repository.BPJSRegistration{
		ID:                7,
		KdProviderPeserta: "existing-provider",
		TglDaftar:         "2026-12-04",
		NoKartu:           "existing-card",
		KdPoli:            "002",
		Keluhan:           "demam",
		Sistole:           120,
		Diastole:          80,
		BeratBadan:        60,
		TinggiBadan:       170,
		RespRate:          18,
		LingkarPerut:      81,
		HeartRate:         70,
		RujukBalik:        1,
	}

	payload, row := buildHadirRegistration(queue, model.Patient{}, existing, 42)

	if payload.KdProviderPeserta != "queue-provider" {
		t.Fatalf("kdProviderPeserta = %q, want queue-provider", payload.KdProviderPeserta)
	}
	if payload.NoKartu != "existing-card" {
		t.Fatalf("noKartu = %q, want existing-card", payload.NoKartu)
	}
	if payload.KdPoli != "002" {
		t.Fatalf("kdPoli = %q, want 002", payload.KdPoli)
	}
	if payload.TglDaftar != "04-12-2026" {
		t.Fatalf("tglDaftar = %q, want 04-12-2026", payload.TglDaftar)
	}
	if payload.Keluhan != "demam" || payload.Sistole != 120 || payload.Diastole != 80 ||
		payload.BeratBadan != 60 || payload.TinggiBadan != 170 || payload.RespRate != 18 ||
		payload.LingkarPerut != 81 || payload.HeartRate != 70 || payload.RujukBalik != 1 {
		t.Fatalf("existing data was not copied: %+v", payload)
	}
	if row.ID != 7 || row.VisitID != 42 {
		t.Fatalf("unexpected registration row: %+v", row)
	}
}

func TestBuildHadirRegistrationFallsBackToExistingProvider(t *testing.T) {
	queue := repository.HadirQueue{
		Date:     "2026-12-05",
		PoliHFIS: "001",
	}
	existing := &repository.BPJSRegistration{
		ID:                7,
		KdProviderPeserta: "existing-provider",
	}

	payload, _ := buildHadirRegistration(queue, model.Patient{}, existing, 42)
	if payload.KdProviderPeserta != "existing-provider" {
		t.Fatalf("kdProviderPeserta = %q, want existing-provider", payload.KdProviderPeserta)
	}
}

func TestHadirRejectsInvalidRequests(t *testing.T) {
	svc := &Service{}
	tests := []struct {
		name string
		req  HadirRequest
	}{
		{name: "empty code", req: HadirRequest{}},
		{name: "negative visit id", req: HadirRequest{Kode: "A001", VisitID: -1}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := svc.Hadir(context.Background(), tt.req); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("err = %v, want ErrInvalidInput", err)
			}
		})
	}
}

func TestPCareDate(t *testing.T) {
	tests := map[string]string{
		"2026-12-05":          "05-12-2026",
		"2026-12-05 08:00:00": "05-12-2026",
		"05-12-2026":          "05-12-2026",
		"":                    "",
	}
	for input, want := range tests {
		if got := pcareDate(input); got != want {
			t.Fatalf("pcareDate(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestHadirPCareStatus(t *testing.T) {
	tests := map[string]string{
		pcare.PendaftaranStatusCreated:   HadirPCareSynced,
		pcare.PendaftaranStatusDuplicate: HadirPCareDuplicate,
		pcare.PendaftaranStatusFailed:    HadirPCareFailed,
		pcare.PendaftaranStatusUnknown:   HadirPCareUnknown,
		"other":                          HadirPCareUnknown,
	}
	for input, want := range tests {
		if got := hadirPCareStatus(input); got != want {
			t.Fatalf("hadirPCareStatus(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestSyntheticPendaftaranEnvelope(t *testing.T) {
	encoded := syntheticPendaftaranEnvelope(pcare.PendaftaranOutcome{
		HTTPStatus: 503,
		Message:    "maintenance",
	})
	var envelope struct {
		MetaData struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"metaData"`
	}
	if err := json.Unmarshal([]byte(encoded), &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.MetaData.Code != 503 || envelope.MetaData.Message != "maintenance" {
		t.Fatalf("unexpected envelope: %+v", envelope)
	}
}

func TestEmptyOrZeroDateTime(t *testing.T) {
	for _, value := range []string{"", "0000-00-00", "0000-00-00 00:00:00", "  "} {
		if !emptyOrZeroDateTime(value) {
			t.Fatalf("emptyOrZeroDateTime(%q) = false", value)
		}
	}
	if emptyOrZeroDateTime("2026-12-05 10:00:00") {
		t.Fatal("a real timestamp must not be treated as empty")
	}
}
