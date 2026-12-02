package repository

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/SonyPradana/simpus-antrian-server/internal/model"
)

func TestNextQueueCode(t *testing.T) {
	tests := []struct {
		prefix string
		number int
		want   string
	}{
		{prefix: "A", number: 1, want: "A001"},
		{prefix: "G", number: 18, want: "G018"},
		{prefix: "C", number: 123, want: "C123"},
	}
	for _, test := range tests {
		if got := NextQueueCode(test.prefix, test.number); got != test.want {
			t.Fatalf("NextQueueCode(%q, %d) = %q, want %q", test.prefix, test.number, got, test.want)
		}
	}
}

func TestParseQueueNumber(t *testing.T) {
	tests := map[string]int{
		"A001":  1,
		"G018":  18,
		"C1234": 1234,
		"":      0,
	}
	for code, want := range tests {
		if got := parseQueueNumber(code); got != want {
			t.Fatalf("parseQueueNumber(%q) = %d, want %d", code, got, want)
		}
	}
}

func TestServerDateTimeFormatKeepsSeconds(t *testing.T) {
	if !strings.Contains(serverDateTimeFormat, "%H:%i:%s") {
		t.Fatalf("server datetime format %q must include seconds", serverDateTimeFormat)
	}
	if !strings.Contains(serverDateTimeQuery, serverDateTimeFormat) {
		t.Fatalf("server datetime query %q must use %q", serverDateTimeQuery, serverDateTimeFormat)
	}
}

func TestQueueTimeJSONContract(t *testing.T) {
	const waktu = "2026-12-01 09:05:07"

	payload, err := json.Marshal(model.Queue{Waktu: waktu})
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		Waktu string `json:"waktu"`
	}
	if err := json.Unmarshal(payload, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Waktu != waktu {
		t.Fatalf("waktu = %q, want %q", decoded.Waktu, waktu)
	}
	if _, err := time.Parse("2006-01-02 15:04:05", decoded.Waktu); err != nil {
		t.Fatalf("waktu %q is not YYYY-MM-DD HH:MM:SS: %v", decoded.Waktu, err)
	}
}
