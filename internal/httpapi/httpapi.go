package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/SonyPradana/simpus-antrian-server/internal/db"
	"github.com/SonyPradana/simpus-antrian-server/internal/service"
)

type Server struct {
	service    *service.Service
	log        *slog.Logger
	apiKey     string
	corsOrigin string

	readyMu       sync.Mutex
	readyChecking bool
	readyPing     func(context.Context) error
}

func New(svc *service.Service, logger *slog.Logger, apiKey, corsOrigin string) *Server {
	return &Server{service: svc, log: logger, apiKey: apiKey, corsOrigin: corsOrigin}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.health)
	mux.HandleFunc("GET /readyz", s.readz)
	mux.Handle("POST /api/v1/apm/lookup", s.withAPIKey(http.HandlerFunc(s.apmLookup)))
	mux.Handle("GET /api/v1/apm/options", s.withAPIKey(http.HandlerFunc(s.apmOptions)))
	mux.Handle("GET /api/v1/apm/poli", s.withAPIKey(http.HandlerFunc(s.apmListPoli)))
	mux.Handle("GET /api/v1/apm/dokter", s.withAPIKey(http.HandlerFunc(s.apmListDoctors)))
	mux.Handle("POST /api/v1/apm/queue", s.withAPIKey(http.HandlerFunc(s.apmQueue)))
	mux.Handle("POST /api/v1/apm/hadir", s.withAPIKey(http.HandlerFunc(s.apmHadir)))
	return s.withRecover(s.withLogging(s.withCORS(s.withTimeout(mux))))
}

// requestTimeout membatasi total durasi handler, termasuk query DB dan PCare.
// Tanpa ini, WriteTimeout HTTP tidak membatalkan goroutine handler yang
// masih menunggu query DB lambat.
const (
	requestTimeout      = 25 * time.Second
	hadirRequestTimeout = 45 * time.Second
)

func requestTimeoutFor(path string) time.Duration {
	if path == "/api/v1/apm/hadir" {
		return hadirRequestTimeout
	}
	return requestTimeout
}

func (s *Server) withTimeout(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// /healthz dan /readyz punya timeout sendiri.
		if r.URL.Path == "/healthz" || r.URL.Path == "/readyz" {
			next.ServeHTTP(w, r)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), requestTimeoutFor(r.URL.Path))
		defer cancel()
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
}

// readz memeriksa kesiapan layanan: apakah koneksi DB masih sehat.
// Mengembalikan 503 jika DB tidak tersedia, 200 jika OK.
func (s *Server) readz(w http.ResponseWriter, r *http.Request) {
	s.readyMu.Lock()
	if s.readyChecking {
		s.readyMu.Unlock()
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"status": "degraded",
			"error":  map[string]any{"code": "READINESS_BUSY", "message": "pemeriksaan kesiapan sedang berjalan"},
		})
		return
	}
	s.readyChecking = true
	s.readyMu.Unlock()
	defer func() {
		s.readyMu.Lock()
		s.readyChecking = false
		s.readyMu.Unlock()
	}()

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	ping := s.readyPing
	if ping == nil {
		ping = s.service.DB().PingContext
	}
	if err := ping(ctx); err != nil {
		status, code, msg := mapError(err)
		writeJSON(w, status, map[string]any{
			"status": "degraded",
			"error":  map[string]any{"code": code, "message": msg},
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ready"})
}

func (s *Server) writeServiceError(w http.ResponseWriter, err error, data any) {
	status, code, message := mapError(err)
	payload := map[string]any{
		"error": map[string]any{
			"code":    code,
			"message": message,
		},
	}
	if data != nil {
		payload["data"] = data
	}
	writeJSON(w, status, payload)
}

func mapError(err error) (int, string, string) {
	// Error driver DB yang mentah (belum dibungkus sentinel) diklasifikasi
	// dulu supaya jatuh ke 503 DB_UNAVAILABLE, bukan 500.
	if dbErr := db.Classify(err); dbErr != err {
		err = dbErr
	}
	switch {
	case errors.Is(err, service.ErrInvalidInput):
		return http.StatusBadRequest, "INVALID_INPUT", cleanMessage(err)
	case errors.Is(err, service.ErrIdentifierMismatch):
		return http.StatusBadRequest, "IDENTIFIER_MISMATCH", cleanMessage(err)
	case errors.Is(err, service.ErrPatientNotFound):
		return http.StatusNotFound, "PATIENT_NOT_FOUND", "pasien tidak ditemukan"
	case errors.Is(err, service.ErrPoliNotFound):
		return http.StatusNotFound, "POLI_NOT_FOUND", "poli tidak ditemukan atau tidak aktif"
	case errors.Is(err, service.ErrDoctorNotFound):
		return http.StatusNotFound, "DOCTOR_NOT_FOUND", "dokter tidak tersedia"
	case errors.Is(err, service.ErrDoctorRequired):
		return http.StatusBadRequest, "DOCTOR_REQUIRED", "dokter harus dipilih karena tersedia lebih dari satu"
	case errors.Is(err, service.ErrPetugasNotFound):
		return http.StatusNotFound, "PETUGAS_NOT_FOUND", "petugas pendaftaran tidak ditemukan atau tidak aktif"
	case errors.Is(err, service.ErrPoscheckNotFound):
		return http.StatusNotFound, "POSCHECK_NOT_FOUND", "lokasi pendaftaran tidak ditemukan"
	case errors.Is(err, service.ErrQuotaExceeded):
		return http.StatusUnprocessableEntity, "QUOTA_EXCEEDED", cleanMessage(err)
	case errors.Is(err, service.ErrBPJSIncomplete):
		return http.StatusUnprocessableEntity, "BPJS_INCOMPLETE", "data BPJS pasien belum lengkap"
	case errors.Is(err, service.ErrBPJSPoliMissing):
		return http.StatusUnprocessableEntity, "BPJS_POLI_MISSING", "kode poli BPJS belum terisi"
	case errors.Is(err, service.ErrBPJSInactive):
		return http.StatusUnprocessableEntity, "BPJS_INACTIVE", "kepersertaan BPJS pasien tidak aktif"
	case errors.Is(err, service.ErrBPJSDOBMismatch):
		return http.StatusUnprocessableEntity, "BPJS_DOB_MISMATCH", "tanggal lahir pasien tidak sesuai dengan data BPJS"
	case errors.Is(err, service.ErrPCareUnavailable):
		return http.StatusBadGateway, "PCARE_UNAVAILABLE", "verifikasi BPJS gagal"
	case errors.Is(err, service.ErrQueueBusy):
		return http.StatusServiceUnavailable, "QUEUE_BUSY", "antrian sedang sibuk, coba lagi"
	case errors.Is(err, service.ErrHadirBusy):
		return http.StatusServiceUnavailable, "HADIR_BUSY", "hadir is already in progress, try again"
	case errors.Is(err, service.ErrHadirQueueNotFound):
		return http.StatusNotFound, "HADIR_NOT_FOUND", "queue not found for today"
	case errors.Is(err, service.ErrVisitNotFound):
		return http.StatusNotFound, "VISIT_NOT_FOUND", "visit not found for this patient"
	case db.IsUnavailable(err):
		return http.StatusServiceUnavailable, "DB_UNAVAILABLE", "koneksi database terputus, coba lagi"
	default:
		var already *service.AlreadyRegisteredError
		if errors.As(err, &already) {
			return http.StatusConflict, "ALREADY_REGISTERED", "pasien sudah terdaftar hari ini"
		}
		return http.StatusInternalServerError, "INTERNAL_ERROR", "terjadi kesalahan pada server"
	}
}

func cleanMessage(err error) string {
	message := err.Error()
	if index := strings.Index(message, ": "); index >= 0 {
		return message[index+2:]
	}
	return message
}

func decodeJSON(w http.ResponseWriter, r *http.Request, target any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return service.ErrInvalidInput
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return service.ErrInvalidInput
	}
	return nil
}

func queryOptionalBool(r *http.Request, key string) (*bool, error) {
	value := strings.TrimSpace(r.URL.Query().Get(key))
	if value == "" {
		return nil, nil
	}
	parsed, err := strconv.ParseBool(value)
	if err != nil {
		return nil, service.ErrInvalidInput
	}
	return &parsed, nil
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(payload)
}

func (s *Server) withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.corsOrigin != "" {
			w.Header().Set("Access-Control-Allow-Origin", s.corsOrigin)
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-API-Key")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
			w.Header().Add("Vary", "Origin")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.ResponseWriter.Write(b)
}

func (s *Server) withLogging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(rec, r)
		status := rec.status
		if status == 0 {
			status = http.StatusOK
		}
		level := slog.LevelInfo
		if status >= 500 {
			level = slog.LevelError
		} else if status >= 400 {
			level = slog.LevelWarn
		}
		s.log.Log(r.Context(), level, "http request",
			"method", r.Method,
			"path", r.URL.Path,
			"status", status,
			"duration", time.Since(start),
		)
	})
}

// withRecover menangkap panic di handler dan mengembalikan JSON 500,
// supaya proses tidak hanya mengandalkan recover internal net/http.
func (s *Server) withRecover(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				s.log.Error("panic recovered", "path", r.URL.Path, "panic", rec)
				writeJSON(w, http.StatusInternalServerError, map[string]any{
					"error": map[string]any{
						"code":    "INTERNAL_ERROR",
						"message": "terjadi kesalahan pada server",
					},
				})
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func (s *Server) Shutdown(ctx context.Context) error {
	return nil
}
