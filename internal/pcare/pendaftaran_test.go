package pcare

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSubmitPendaftaranSuccess(t *testing.T) {
	var calls int32
	client, server := newPendaftaranClient(t, func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		if r.URL.Path != "/pendaftaran" {
			t.Errorf("path = %s, want /pendaftaran", r.URL.Path)
		}
		if got := r.Header.Get("X-cons-id"); got != "cons" {
			t.Errorf("X-cons-id = %q", got)
		}
		if got := r.Header.Get("X-timestamp"); got == "" {
			t.Error("X-timestamp is empty")
		}
		if got := r.Header.Get("X-signature"); got == "" {
			t.Error("X-signature is empty")
		}
		if got := r.Header.Get("X-Authorization"); !strings.HasPrefix(got, "Basic ") {
			t.Errorf("X-Authorization = %q", got)
		}
		if got := r.Header.Get("user_key"); got != "key" {
			t.Errorf("user_key = %q", got)
		}
		if got := r.Header.Get("Content-Type"); got != "text/plain" {
			t.Errorf("Content-Type = %q, want text/plain", got)
		}
		body, _ := io.ReadAll(r.Body)
		var payload map[string]any
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Errorf("decode payload: %v", err)
		}
		if payload["noKartu"] != "0000000000001" {
			t.Errorf("noKartu = %v", payload["noKartu"])
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"metaData":{"code":201,"message":"CREATED"},"response":{"noKunjungan":"123"}}`)
	}, 2*time.Second)
	defer server.Close()

	outcome, err := client.SubmitPendaftaran(context.Background(), testPendaftaranPayload())
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Status != PendaftaranStatusCreated {
		t.Fatalf("status = %q, want %q", outcome.Status, PendaftaranStatusCreated)
	}
	if outcome.Attempts != 1 {
		t.Fatalf("attempts = %d, want 1", outcome.Attempts)
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("calls = %d, want 1", got)
	}
	var envelope map[string]any
	if err := json.Unmarshal(outcome.Envelope, &envelope); err != nil {
		t.Fatal(err)
	}
	meta, _ := envelope["metaData"].(map[string]any)
	if meta["message"] != "CREATED" {
		t.Fatalf("message = %v, want CREATED", meta["message"])
	}
	response, _ := envelope["response"].(map[string]any)
	if response["noKunjungan"] != "123" {
		t.Fatalf("decoded response = %v", envelope["response"])
	}
}

func TestSubmitPendaftaranRetriesOn5xx(t *testing.T) {
	var calls int32
	client, server := newPendaftaranClient(t, func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&calls, 1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, `{"metaData":{"code":503,"message":"maintenance"}}`)
			return
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"metaData":{"code":201,"message":"CREATED"},"response":{"noKunjungan":"123"}}`)
	}, 2*time.Second)
	defer server.Close()

	outcome, err := client.SubmitPendaftaran(context.Background(), testPendaftaranPayload())
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Status != PendaftaranStatusCreated {
		t.Fatalf("status = %q, want created", outcome.Status)
	}
	if outcome.Attempts != 2 {
		t.Fatalf("attempts = %d, want 2", outcome.Attempts)
	}
	if got := atomic.LoadInt32(&calls); got != 2 {
		t.Fatalf("calls = %d, want 2", got)
	}
}

func TestSubmitPendaftaranDoesNotRetryOn4xx(t *testing.T) {
	var calls int32
	client, server := newPendaftaranClient(t, func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"metaData":{"code":400,"message":"data tidak valid"}}`)
	}, 2*time.Second)
	defer server.Close()

	outcome, err := client.SubmitPendaftaran(context.Background(), testPendaftaranPayload())
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Status != PendaftaranStatusFailed {
		t.Fatalf("status = %q, want failed", outcome.Status)
	}
	if outcome.Attempts != 1 {
		t.Fatalf("attempts = %d, want 1", outcome.Attempts)
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("calls = %d, want 1", got)
	}
}

func TestSubmitPendaftaranDuplicate(t *testing.T) {
	client, server := newPendaftaranClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusPreconditionFailed)
		_, _ = io.WriteString(w, `{"metaData":{"code":412,"message":"Peserta sudah terdaftar"}}`)
	}, 2*time.Second)
	defer server.Close()

	outcome, err := client.SubmitPendaftaran(context.Background(), testPendaftaranPayload())
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Status != PendaftaranStatusDuplicate {
		t.Fatalf("status = %q, want duplicate", outcome.Status)
	}
	if outcome.Attempts != 1 {
		t.Fatalf("attempts = %d, want 1", outcome.Attempts)
	}
}

func TestSubmitPendaftaranRetriesOnMeta5xx(t *testing.T) {
	var calls int32
	client, server := newPendaftaranClient(t, func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&calls, 1) == 1 {
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, `{"metaData":{"code":500,"message":"internal"}}`)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"metaData":{"code":200,"message":"CREATED"},"response":{"noKunjungan":"123"}}`)
	}, 2*time.Second)
	defer server.Close()

	outcome, err := client.SubmitPendaftaran(context.Background(), testPendaftaranPayload())
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Status != PendaftaranStatusCreated {
		t.Fatalf("status = %q, want created", outcome.Status)
	}
	if outcome.Attempts != 2 {
		t.Fatalf("attempts = %d, want 2", outcome.Attempts)
	}
}

func TestSubmitPendaftaranTimeoutIsUnknown(t *testing.T) {
	var calls int32
	client, server := newPendaftaranClient(t, func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		time.Sleep(80 * time.Millisecond)
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"metaData":{"code":201,"message":"CREATED"}}`)
	}, 20*time.Millisecond)
	defer server.Close()

	outcome, err := client.SubmitPendaftaran(context.Background(), testPendaftaranPayload())
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Status != PendaftaranStatusUnknown {
		t.Fatalf("status = %q, want unknown", outcome.Status)
	}
	if outcome.Attempts != 2 {
		t.Fatalf("attempts = %d, want 2", outcome.Attempts)
	}
	if got := atomic.LoadInt32(&calls); got != 2 {
		t.Fatalf("calls = %d, want 2", got)
	}
}

func TestSubmitPendaftaranDecryptsResponse(t *testing.T) {
	const plain = `{"noKunjungan":"456","kdPoli":"001"}`
	client, server := newPendaftaranClient(t, func(w http.ResponseWriter, r *http.Request) {
		timestamp := r.Header.Get("X-timestamp")
		encoded := encryptTestResponse(t, plain, "cons", "secret", timestamp)
		envelope, _ := json.Marshal(map[string]any{
			"metaData": map[string]any{"code": 201, "message": "CREATED"},
			"response": encoded,
		})
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write(envelope)
	}, 2*time.Second)
	defer server.Close()

	outcome, err := client.SubmitPendaftaran(context.Background(), testPendaftaranPayload())
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Status != PendaftaranStatusCreated {
		t.Fatalf("status = %q, want created", outcome.Status)
	}
	var envelope struct {
		Response struct {
			NoKunjungan string `json:"noKunjungan"`
		} `json:"response"`
	}
	if err := json.Unmarshal(outcome.Envelope, &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Response.NoKunjungan != "456" {
		t.Fatalf("decrypted noKunjungan = %q, want 456", envelope.Response.NoKunjungan)
	}
}

func newPendaftaranClient(t *testing.T, handler http.HandlerFunc, timeout time.Duration) (*Client, *httptest.Server) {
	t.Helper()
	server := httptest.NewServer(handler)
	client := New(Settings{
		ConsID:       "cons",
		ConsSecret:   "secret",
		User:         "user",
		Pass:         "pass",
		UserKey:      "key",
		KodeAplikasi: "095",
		Enabled:      true,
		BaseURL:      server.URL,
		Mode:         "warn",
		UserAgent:    "test",
		HTTPTimeout:  timeout,
	})
	return client, server
}

func testPendaftaranPayload() PendaftaranPayload {
	return PendaftaranPayload{
		KdProviderPeserta: "1101U164",
		TglDaftar:         "05-12-2026",
		NoKartu:           "0000000000001",
		KdPoli:            "001",
		KunjSakit:         true,
		Sistole:           50,
		Diastole:          50,
		BeratBadan:        50,
		TinggiBadan:       50,
		RespRate:          50,
		LingkarPerut:      50,
		HeartRate:         50,
		KdTkp:             "10",
	}
}

func encryptTestResponse(t *testing.T, plain, consID, secret, timestamp string) string {
	t.Helper()
	key := sha256.Sum256([]byte(consID + secret + timestamp))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		t.Fatal(err)
	}
	padding := aes.BlockSize - len(plain)%aes.BlockSize
	padded := append([]byte(plain), bytesRepeat(byte(padding), padding)...)
	encrypted := make([]byte, len(padded))
	cipher.NewCBCEncrypter(block, key[:aes.BlockSize]).CryptBlocks(encrypted, padded)
	return base64.StdEncoding.EncodeToString(encrypted)
}

func bytesRepeat(value byte, count int) []byte {
	result := make([]byte, count)
	for index := range result {
		result[index] = value
	}
	return result
}
