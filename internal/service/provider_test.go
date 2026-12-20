package service

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/SonyPradana/simpus-antrian-server/internal/model"
)

func TestResolveRegistrationFaskes(t *testing.T) {
	bpjs := model.Patient{ID: "000001", IsBPJS: true}
	umum := model.Patient{ID: "000002"}

	tests := []struct {
		name     string
		patient  model.Patient
		status   model.BPJSStatus
		wantName string
		wantCode string
	}{
		{
			name:     "PCare provider pair is kept",
			patient:  bpjs,
			status:   model.BPJSStatus{ProviderName: " dr. Budi Laksono", ProviderCode: "1101U164"},
			wantName: "dr. Budi Laksono",
			wantCode: "1101U164",
		},
		{
			name:     "PCare name without code keeps the name",
			patient:  bpjs,
			status:   model.BPJSStatus{ProviderName: "Lerep"},
			wantName: "Lerep",
			wantCode: "",
		},
		{
			name:     "code without a usable name is discarded",
			patient:  bpjs,
			status:   model.BPJSStatus{ProviderCode: "11021402"},
			wantName: "",
			wantCode: "",
		},
		{
			name:     "missing provider stays empty",
			patient:  bpjs,
			wantName: "",
			wantCode: "",
		},
		{
			name:     "placeholder provider stays empty",
			patient:  bpjs,
			status:   model.BPJSStatus{ProviderName: "Tidak Ada", ProviderCode: "11021402"},
			wantName: "",
			wantCode: "",
		},
		{
			name:     "lbl_namaprovider placeholder stays empty",
			patient:  bpjs,
			status:   model.BPJSStatus{ProviderName: "lbl_namaprovider", ProviderCode: "11021402"},
			wantName: "",
			wantCode: "",
		},
		{
			name:     "non BPJS never gets a BPJS faskes",
			patient:  umum,
			status:   model.BPJSStatus{ProviderName: "Lerep", ProviderCode: "11021402"},
			wantName: "",
			wantCode: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := resolveRegistrationFaskes(tt.patient, tt.status)
			if got.Name != tt.wantName || got.Code != tt.wantCode {
				t.Fatalf("faskes = %+v, want name %q code %q", got, tt.wantName, tt.wantCode)
			}
		})
	}
}

func TestResolvedFaskesName(t *testing.T) {
	tests := []struct {
		name         string
		providerName string
		want         string
	}{
		{name: "provider wins", providerName: " Lerep ", want: "Lerep"},
		{name: "missing provider stays empty", want: ""},
		{name: "placeholder is ignored", providerName: "Tidak Ada", want: ""},
		{name: "whitespace stays empty", providerName: "   ", want: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := resolvedFaskesName(tt.providerName); got != tt.want {
				t.Fatalf("faskes = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestPickPoscheckID(t *testing.T) {
	options := []model.RegistrationOption{
		{ID: "01", Name: "Puskesmas Induk"},
		{ID: "02", Name: "PKD LEREP"},
	}

	tests := []struct {
		name       string
		configured string
		want       string
	}{
		{name: "zero padded ID is canonicalized", configured: "1", want: "01"},
		{name: "matching ID is kept", configured: "02", want: "02"},
		{name: "unknown ID is kept", configured: "99", want: "99"},
		{name: "empty ID stays empty", want: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := pickPoscheckID(tt.configured, options); got != tt.want {
				t.Fatalf("poscheck ID = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestPickLocationName(t *testing.T) {
	options := []model.RegistrationOption{
		{ID: "01", Name: "Puskesmas Induk "},
		{ID: "02", Name: "PKD LEREP"},
	}

	tests := []struct {
		name       string
		configured string
		poscheckID string
		options    []model.RegistrationOption
		want       string
	}{
		{name: "configured location wins", configured: "Puskesmas Induk", poscheckID: "02", options: options, want: "Puskesmas Induk"},
		{name: "selected poscheck is used", poscheckID: "02", options: options, want: "PKD LEREP"},
		{name: "zero padded ID matches plain ID", poscheckID: "1", options: options, want: "Puskesmas Induk"},
		{name: "single poscheck is used", poscheckID: "99", options: options[:1], want: "Puskesmas Induk"},
		{name: "ambiguous without match stays empty", poscheckID: "99", options: options, want: ""},
		{name: "configured value is trimmed", configured: "  Puskesmas Induk  ", poscheckID: "01", options: options, want: "Puskesmas Induk"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := pickLocationName(tt.configured, tt.poscheckID, tt.options); got != tt.want {
				t.Fatalf("location = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestAPMResultIncludesFaskes(t *testing.T) {
	bpjsResult := apmResultFromRegistration(model.RegistrationResult{
		BPJS:     model.BPJSStatus{ProviderName: "Lerep"},
		Location: "PKD LEREP",
	})
	if bpjsResult.Faskes != "Lerep" {
		t.Fatalf("BPJS faskes = %q, want %q", bpjsResult.Faskes, "Lerep")
	}
	if bpjsResult.BPJS == nil || bpjsResult.BPJS.ProviderName != "Lerep" {
		t.Fatalf("BPJS response provider = %+v, want Lerep", bpjsResult.BPJS)
	}
	if bpjsResult.Location != "PKD LEREP" {
		t.Fatalf("location = %q, want %q", bpjsResult.Location, "PKD LEREP")
	}

	missingResult := apmResultFromRegistration(model.RegistrationResult{
		BPJS:     model.BPJSStatus{IsBPJS: true},
		Location: "PKD LEREP",
	})
	if missingResult.Faskes != "" {
		t.Fatalf("BPJS faskes without provider = %q, want empty", missingResult.Faskes)
	}

	umumResult := apmResultFromRegistration(model.RegistrationResult{Location: "PKD LEREP"})
	if umumResult.Faskes != "" {
		t.Fatalf("UMUM faskes = %q, want empty", umumResult.Faskes)
	}

	payload, err := json.Marshal(umumResult)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(payload), `"faskes"`) {
		t.Fatalf("JSON = %s, want no faskes field", payload)
	}
	if !strings.Contains(string(payload), `"lokasi":"PKD LEREP"`) {
		t.Fatalf("JSON = %s, want lokasi field", payload)
	}
}

func TestAPMResultPatientFields(t *testing.T) {
	result := apmResultFromRegistration(model.RegistrationResult{
		Patient: model.Patient{
			Alamat:      "Jl. Melati No. 1",
			JenisPasien: "BPJS NON PBI FASKES LUAR",
		},
		Location: "PKD LEREP",
	})
	payload, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{
		`"alamat":"Jl. Melati No. 1"`,
		`"jenis_pasien":"BPJS NON PBI FASKES LUAR"`,
		`"lokasi":"PKD LEREP"`,
	} {
		if !strings.Contains(string(payload), want) {
			t.Fatalf("JSON = %s, want %s", payload, want)
		}
	}
	if strings.Contains(string(payload), `"faskes"`) {
		t.Fatalf("JSON = %s, want no faskes without a PCare provider", payload)
	}
}

func TestAPMResultOmitsEmptyJenisPasienButKeepsAlamat(t *testing.T) {
	result := apmResultFromRegistration(model.RegistrationResult{
		Patient: model.Patient{ID: "000001"},
	})
	payload, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(payload), `"alamat":""`) {
		t.Fatalf("JSON = %s, want alamat always present", payload)
	}
	if strings.Contains(string(payload), `"jenis_pasien"`) {
		t.Fatalf("JSON = %s, want empty jenis_pasien omitted", payload)
	}
}
