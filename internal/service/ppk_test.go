package service

import "testing"

func TestPPKCocokValue(t *testing.T) {
	tests := []struct {
		name         string
		isBPJS       bool
		providerCode string
		kodeFaskes   string
		want         any
	}{
		{"non-BPJS is NULL", false, "11021402", "11021402", nil},
		{"matching faskes", true, "11021402", "11021402", "1"},
		{"matching after trim", true, " 11021402 ", "11021402", "1"},
		{"different faskes", true, "11021401", "11021402", "0"},
		{"empty provider code", true, "", "11021402", "0"},
		{"empty healthcenter code", true, "11021402", "", "0"},
		{"both empty", true, "", "", "0"},
	}
	for _, test := range tests {
		got := ppkCocokValue(test.isBPJS, test.providerCode, test.kodeFaskes)
		if got != test.want {
			t.Fatalf("%s: ppkCocokValue(%v, %q, %q) = %v, want %v",
				test.name, test.isBPJS, test.providerCode, test.kodeFaskes, got, test.want)
		}
	}
}
