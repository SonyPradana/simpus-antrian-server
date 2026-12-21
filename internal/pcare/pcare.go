package pcare

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	ErrDisabled      = errors.New("pcare is disabled")
	ErrNotConfigured = errors.New("pcare credentials are incomplete")
	ErrNotRegistered = errors.New("participant not found")
	ErrBreakerOpen   = errors.New("pcare circuit breaker is open")
)

type httpError struct {
	Status int
	Body   string
}

func (e *httpError) Error() string { return fmt.Sprintf("pcare http %d: %s", e.Status, e.Body) }

type Settings struct {
	ConsID       string
	ConsSecret   string
	User         string
	Pass         string
	UserKey      string
	KodeFaskes   string
	KodeAplikasi string
	Enabled      bool
	BaseURL      string
	Mode         string
	UserAgent    string
	CacheTTL     time.Duration
	HTTPTimeout  time.Duration
}

type Participant struct {
	NoKartu          string   `json:"noKartu"`
	Nama             string   `json:"nama"`
	HubunganKeluarga string   `json:"hubunganKeluarga"`
	Sex              string   `json:"sex"`
	TglLahir         string   `json:"tglLahir"`
	TglMulaiAktif    string   `json:"tglMulaiAktif"`
	TglAkhirBerlaku  string   `json:"tglAkhirBerlaku"`
	KdProviderPst    Provider `json:"kdProviderPst"`
	KdProviderGigi   Provider `json:"kdProviderGigi"`
	JnsKelas         CodeName `json:"jnsKelas"`
	JnsPeserta       CodeName `json:"jnsPeserta"`
	GolDarah         string   `json:"golDarah"`
	NoHP             string   `json:"noHP"`
	NoKTP            string   `json:"noKTP"`
	PstProl          string   `json:"pstProl"`
	PstPrb           string   `json:"pstPrb"`
	Aktif            bool     `json:"aktif"`
	KetAktif         string   `json:"ketAktif"`
	Asuransi         Asuransi `json:"asuransi"`
	Tunggakan        int      `json:"tunggakan"`
}

type Provider struct {
	KdProvider string `json:"kdProvider"`
	NmProvider string `json:"nmProvider"`
}

type CodeName struct {
	Kode string `json:"kode"`
	Nama string `json:"nama"`
}

type Asuransi struct {
	KdAsuransi string `json:"kdAsuransi"`
	NmAsuransi string `json:"nmAsuransi"`
	NoAsuransi string `json:"noAsuransi"`
	COB        bool   `json:"cob"`
}

type envelope struct {
	MetaData struct {
		Code    any    `json:"code"`
		Message string `json:"message"`
	} `json:"metaData"`
	Response json.RawMessage `json:"response"`
}

type cacheEntry struct {
	participant *Participant
	expiresAt   time.Time
}

const maxCacheEntries = 1024

type Client struct {
	settings Settings
	http     *http.Client
	mu       sync.Mutex
	cache    map[string]cacheEntry

	// Circuit breaker sederhana.
	breakerMu      sync.Mutex
	consecFailures int
	openUntil      time.Time
}

func LoadSettings(ctx context.Context, db *sql.DB, baseURL, mode, kodeAplikasi, userKey, userAgent string, cacheTTL, httpTimeout time.Duration) (Settings, error) {
	query := `
SELECT
	COALESCE(cons_user, ''),
	COALESCE(cons_pass, ''),
	COALESCE(pcare_user, ''),
	COALESCE(pcare_pass, ''),
	COALESCE(kode_bpjs, ''),
	COALESCE(bridging_online, 0),
	COALESCE((
		SELECT NULLIF(TRIM(keterangan), '')
		FROM finger_userkey
		WHERE TRIM(COALESCE(keterangan, '')) NOT IN ('', '0')
		ORDER BY id
		LIMIT 1
	), ''),
	COALESCE((
		SELECT NULLIF(TRIM(userkey), '')
		FROM finger_mjkn_userkey
		ORDER BY id DESC
		LIMIT 1
	), '')
FROM healthcenters
ORDER BY id
LIMIT 1`

	var (
		settings  Settings
		online    int
		legacyKey string
		mjknKey   string
	)
	err := db.QueryRowContext(ctx, query).Scan(
		&settings.ConsID,
		&settings.ConsSecret,
		&settings.User,
		&settings.Pass,
		&settings.KodeFaskes,
		&online,
		&legacyKey,
		&mjknKey,
	)
	if err != nil {
		return Settings{}, err
	}

	settings.BaseURL = strings.TrimRight(baseURL, "/")
	settings.Mode = strings.ToLower(mode)
	settings.KodeAplikasi = kodeAplikasi
	settings.UserKey = resolveUserKey(userKey, healthcenterUserKey(ctx, db), legacyKey, mjknKey)
	settings.UserAgent = userAgent
	settings.CacheTTL = cacheTTL
	settings.HTTPTimeout = httpTimeout
	settings.Enabled = online == 1 &&
		settings.ConsID != "" &&
		settings.ConsSecret != "" &&
		settings.User != "" &&
		settings.Pass != "" &&
		settings.UserKey != ""
	return settings, nil
}

// healthcenterUserKey membaca kolom opsional healthcenters.user_key. Sebagian
// instalasi SIMPUS menyimpan user_key PCare di sana, sebagian tidak punya
// kolomnya sama sekali; kolom yang tidak ada dianggap kosong.
func healthcenterUserKey(ctx context.Context, db *sql.DB) string {
	var exists int
	err := db.QueryRowContext(ctx, `
SELECT COUNT(*)
FROM information_schema.columns
WHERE table_schema = DATABASE()
  AND table_name = 'healthcenters'
  AND column_name = 'user_key'`).Scan(&exists)
	if err != nil || exists == 0 {
		return ""
	}

	var key string
	if err := db.QueryRowContext(ctx, "SELECT COALESCE(user_key, '') FROM healthcenters ORDER BY id LIMIT 1").Scan(&key); err != nil {
		return ""
	}
	return strings.TrimSpace(key)
}

// resolveUserKey memilih user_key PCare. Nilai eksplisit dari environment
// menang, lalu healthcenters.user_key, finger_userkey.keterangan, dan terakhir
// finger_mjkn_userkey.userkey sebagai fallback instalasi lama. Fallback MJKN
// dipertahankan hanya agar upgrade tidak mematikan PCare; isi PCARE_USER_KEY
// atau finger_userkey dengan user_key PCare yang benar.
func resolveUserKey(explicit, healthcenter, legacy, mjkn string) string {
	for _, candidate := range []string{explicit, healthcenter, legacy, mjkn} {
		candidate = strings.TrimSpace(candidate)
		if candidate != "" && candidate != "0" {
			return candidate
		}
	}
	return ""
}

func New(settings Settings) *Client {
	return &Client{
		settings: settings,
		http:     &http.Client{Timeout: settings.HTTPTimeout},
		cache:    map[string]cacheEntry{},
	}
}

func (c *Client) Enabled() bool {
	return c.settings.Enabled && c.settings.Mode != "off"
}

// KodeFaskes returns healthcenters.kode_bpjs loaded at startup.
func (c *Client) KodeFaskes() string {
	return strings.TrimSpace(c.settings.KodeFaskes)
}

func (c *Client) Verify(ctx context.Context, noKartu string) (*Participant, error) {
	if !c.Enabled() {
		return nil, ErrDisabled
	}
	if c.settings.ConsID == "" || c.settings.ConsSecret == "" || c.settings.User == "" || c.settings.Pass == "" || c.settings.UserKey == "" || c.settings.KodeAplikasi == "" {
		return nil, ErrNotConfigured
	}

	noKartu = strings.TrimSpace(noKartu)
	if noKartu == "" {
		return nil, ErrNotRegistered
	}
	if cached, ok := c.fromCache(noKartu); ok {
		return cached, nil
	}
	if !c.allow() {
		return nil, ErrBreakerOpen
	}

	timestamp := strconv.FormatInt(time.Now().Unix(), 10)
	participant, err := c.fetchWithRetry(ctx, noKartu, timestamp)
	if err != nil {
		c.recordFailure()
		return nil, err
	}
	c.recordSuccess()
	c.storeCache(noKartu, participant)
	return participant, nil
}

// PendaftaranPayload is the PCare pendaftaran request body. Field names match
// the legacy Bpjs::process_bpjs_data payload.
type PendaftaranPayload struct {
	KdProviderPeserta string `json:"kdProviderPeserta"`
	TglDaftar         string `json:"tglDaftar"`
	NoKartu           string `json:"noKartu"`
	KdPoli            string `json:"kdPoli"`
	Keluhan           string `json:"keluhan"`
	KunjSakit         bool   `json:"kunjSakit"`
	Sistole           int    `json:"sistole"`
	Diastole          int    `json:"diastole"`
	BeratBadan        int    `json:"beratBadan"`
	TinggiBadan       int    `json:"tinggiBadan"`
	RespRate          int    `json:"respRate"`
	LingkarPerut      int    `json:"lingkarPerut"`
	HeartRate         int    `json:"heartRate"`
	RujukBalik        int    `json:"rujukBalik"`
	KdTkp             string `json:"kdTkp"`
}

const (
	PendaftaranStatusCreated   = "created"
	PendaftaranStatusDuplicate = "duplicate"
	PendaftaranStatusFailed    = "failed"
	PendaftaranStatusUnknown   = "unknown"
)

// PendaftaranOutcome describes one PCare pendaftaran call, including all
// attempts. Envelope is the response envelope with the encrypted response
// decrypted when possible; it is suitable for bpjs_registrations.ws_response.
type PendaftaranOutcome struct {
	Attempts    int
	HTTPStatus  int
	MetaCode    int
	Message     string
	Status      string
	Envelope    []byte
	RawResponse []byte

	retryable bool
}

// SubmitPendaftaran sends a pendaftaran (visit registration) to PCare. It
// retries once on transport/timeout errors, HTTP 5xx, and metaData.code >= 500.
// Other 4xx responses are not retried. A 412 response that says the participant
// is already registered is classified as duplicate.
func (c *Client) SubmitPendaftaran(ctx context.Context, payload PendaftaranPayload) (PendaftaranOutcome, error) {
	if !c.Enabled() {
		return PendaftaranOutcome{}, ErrDisabled
	}
	if c.settings.BaseURL == "" || c.settings.ConsID == "" || c.settings.ConsSecret == "" ||
		c.settings.User == "" || c.settings.Pass == "" || c.settings.UserKey == "" ||
		c.settings.KodeAplikasi == "" {
		return PendaftaranOutcome{}, ErrNotConfigured
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return PendaftaranOutcome{}, fmt.Errorf("encode pendaftaran: %w", err)
	}

	var outcome PendaftaranOutcome
	for attempt := 1; attempt <= 2; attempt++ {
		outcome = c.submitPendaftaranOnce(ctx, body)
		outcome.Attempts = attempt
		if !outcome.retryable || attempt == 2 || ctx.Err() != nil {
			break
		}
		select {
		case <-ctx.Done():
			return outcome, nil
		case <-time.After(300 * time.Millisecond):
		}
	}
	return outcome, nil
}

func (c *Client) submitPendaftaranOnce(ctx context.Context, body []byte) PendaftaranOutcome {
	timestamp := strconv.FormatInt(time.Now().Unix(), 10)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.settings.BaseURL+"/pendaftaran", bytes.NewReader(body))
	if err != nil {
		return PendaftaranOutcome{
			Status:  PendaftaranStatusUnknown,
			Message: err.Error(),
		}
	}

	request.Header.Set("Accept", "application/json")
	request.Header.Set("Content-Type", "text/plain")
	request.Header.Set("User-Agent", c.settings.UserAgent)
	request.Header.Set("X-cons-id", c.settings.ConsID)
	request.Header.Set("X-Timestamp", timestamp)
	request.Header.Set("X-Signature", signature(c.settings.ConsID, c.settings.ConsSecret, timestamp))
	authorization := c.settings.User + ":" + c.settings.Pass + ":" + c.settings.KodeAplikasi
	request.Header.Set("X-Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(authorization)))
	request.Header.Set("user_key", c.settings.UserKey)

	response, err := c.http.Do(request)
	if err != nil {
		return PendaftaranOutcome{
			Status:    PendaftaranStatusUnknown,
			Message:   err.Error(),
			retryable: ctx.Err() == nil,
		}
	}
	defer response.Body.Close()

	responseBody, err := io.ReadAll(io.LimitReader(response.Body, 4<<20))
	if err != nil {
		return PendaftaranOutcome{
			Status:     PendaftaranStatusUnknown,
			Message:    err.Error(),
			HTTPStatus: response.StatusCode,
			retryable:  ctx.Err() == nil,
		}
	}
	return c.classifyPendaftaran(response.StatusCode, responseBody, timestamp)
}

func (c *Client) classifyPendaftaran(httpStatus int, body []byte, timestamp string) PendaftaranOutcome {
	metaCode, message, valid := parsePendaftaranMeta(body)
	if strings.TrimSpace(message) == "" {
		message = http.StatusText(httpStatus)
	}

	outcome := PendaftaranOutcome{
		HTTPStatus:  httpStatus,
		MetaCode:    metaCode,
		Message:     message,
		Envelope:    normalizeEnvelope(body, c.settings.ConsID, c.settings.ConsSecret, timestamp),
		RawResponse: body,
	}

	switch {
	case httpStatus >= 500:
		outcome.Status = PendaftaranStatusFailed
		outcome.retryable = true
	case metaCode >= 500:
		outcome.Status = PendaftaranStatusFailed
		outcome.retryable = true
	case metaCode == 200 || metaCode == 201:
		outcome.Status = PendaftaranStatusCreated
	case httpStatus == 201 && valid:
		outcome.Status = PendaftaranStatusCreated
	case isDuplicatePendaftaran(httpStatus, metaCode, message):
		outcome.Status = PendaftaranStatusDuplicate
	default:
		outcome.Status = PendaftaranStatusFailed
		if strings.TrimSpace(message) == "" {
			outcome.Message = "respons PCare tidak dikenali"
		}
	}
	return outcome
}

func parsePendaftaranMeta(body []byte) (int, string, bool) {
	var value struct {
		MetaData *struct {
			Code    any    `json:"code"`
			Message string `json:"message"`
		} `json:"metaData"`
		Code    any    `json:"code"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(body, &value); err != nil {
		return 0, "", false
	}
	if value.MetaData != nil {
		return intValue(value.MetaData.Code), strings.TrimSpace(value.MetaData.Message), true
	}
	if value.Code != nil || strings.TrimSpace(value.Message) != "" {
		return intValue(value.Code), strings.TrimSpace(value.Message), true
	}
	return 0, "", false
}

func intValue(value any) int {
	switch typed := value.(type) {
	case float64:
		return int(typed)
	case json.Number:
		number, _ := typed.Int64()
		return int(number)
	case string:
		number, _ := strconv.Atoi(strings.TrimSpace(typed))
		return number
	default:
		return 0
	}
}

func isDuplicatePendaftaran(httpStatus, metaCode int, message string) bool {
	if httpStatus != http.StatusConflict && httpStatus != http.StatusPreconditionFailed &&
		metaCode != http.StatusConflict && metaCode != http.StatusPreconditionFailed {
		return false
	}
	message = strings.ToLower(strings.TrimSpace(message))
	for _, marker := range []string{
		"sudah terdaftar",
		"telah terdaftar",
		"already registered",
		"already exists",
		"sudah ada",
	} {
		if strings.Contains(message, marker) {
			return true
		}
	}
	return false
}

// normalizeEnvelope rewrites the PCare response field to decoded JSON when it
// is encrypted, so ws_response remains readable by the legacy UI. If decoding
// fails the original envelope is kept.
func normalizeEnvelope(body []byte, consID, secret, timestamp string) []byte {
	var envelope map[string]any
	if err := json.Unmarshal(body, &envelope); err != nil {
		return body
	}

	raw, ok := envelope["response"]
	if ok && raw != nil {
		if encoded, isString := raw.(string); isString {
			decoded, err := decrypt(encoded, consID, secret, timestamp)
			if err == nil {
				var value any
				if json.Unmarshal(decoded, &value) == nil {
					envelope["response"] = value
				} else {
					envelope["response"] = string(decoded)
				}
			}
		}
	}

	normalized, err := json.Marshal(envelope)
	if err != nil {
		return body
	}
	return normalized
}

// allow melaporkan apakah request boleh dikirim ke PCare.
// Breaker terbuka (open) saat kegagalan beruntun melewati batas.
func (c *Client) allow() bool {
	c.breakerMu.Lock()
	defer c.breakerMu.Unlock()
	if time.Now().Before(c.openUntil) {
		return false
	}
	return true
}

func (c *Client) recordSuccess() {
	c.breakerMu.Lock()
	defer c.breakerMu.Unlock()
	c.consecFailures = 0
	c.openUntil = time.Time{}
}

const (
	breakerThreshold = 3
	breakerCooldown  = 30 * time.Second
)

func (c *Client) recordFailure() {
	c.breakerMu.Lock()
	defer c.breakerMu.Unlock()
	c.consecFailures++
	if c.consecFailures >= breakerThreshold {
		c.openUntil = time.Now().Add(breakerCooldown)
		c.consecFailures = 0
	}
}

// fetchWithRetry mengulang sekali untuk error jaringan/5xx.
// Retry tidak dilakukan untuk 4xx atau data peserta tidak ditemukan.
func (c *Client) fetchWithRetry(ctx context.Context, noKartu, timestamp string) (*Participant, error) {
	participant, err := c.fetch(ctx, noKartu, timestamp)
	if err == nil || !retryable(err) || ctx.Err() != nil {
		return participant, err
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(300 * time.Millisecond):
	}
	return c.fetch(ctx, noKartu, timestamp)
}

func retryable(err error) bool {
	var httpErr *httpError
	if errors.As(err, &httpErr) {
		return httpErr.Status >= 500
	}
	// Error transport (timeout, DNS, connection refused) layak retry.
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "connection refused") ||
		strings.Contains(message, "connection reset") ||
		strings.Contains(message, "timeout")
}

func (c *Client) fetch(ctx context.Context, noKartu, timestamp string) (*Participant, error) {
	requestURL := c.settings.BaseURL + "/peserta/" + url.PathEscape(noKartu)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL, nil)
	if err != nil {
		return nil, err
	}

	request.Header.Set("Accept", "application/json")
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("User-Agent", c.settings.UserAgent)
	request.Header.Set("X-cons-id", c.settings.ConsID)
	request.Header.Set("X-Timestamp", timestamp)
	request.Header.Set("X-Signature", signature(c.settings.ConsID, c.settings.ConsSecret, timestamp))
	authorization := c.settings.User + ":" + c.settings.Pass + ":" + c.settings.KodeAplikasi
	request.Header.Set("X-Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(authorization)))
	request.Header.Set("user_key", c.settings.UserKey)

	response, err := c.http.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()

	body, err := io.ReadAll(io.LimitReader(response.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if response.StatusCode != http.StatusOK {
		return nil, &httpError{Status: response.StatusCode, Body: httpErrorDetail(response, body)}
	}

	var env envelope
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, fmt.Errorf("decode pcare envelope: %w", err)
	}
	if len(env.Response) == 0 || string(env.Response) == "null" {
		return nil, fmt.Errorf("pcare error %v: %s", env.MetaData.Code, env.MetaData.Message)
	}

	payload, err := decodeResponse(env.Response, c.settings.ConsID, c.settings.ConsSecret, timestamp)
	if err != nil {
		return nil, err
	}

	var participant Participant
	if err := json.Unmarshal(payload, &participant); err != nil {
		return nil, fmt.Errorf("decode participant: %w", err)
	}
	if participant.NoKartu == "" {
		return nil, ErrNotRegistered
	}
	return &participant, nil
}

func signature(consID, secret, timestamp string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(consID + "&" + timestamp))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func decodeResponse(raw json.RawMessage, consID, secret, timestamp string) ([]byte, error) {
	trimmed := strings.TrimSpace(string(raw))
	if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		return []byte(trimmed), nil
	}
	if !strings.HasPrefix(trimmed, `"`) {
		return nil, fmt.Errorf("unexpected pcare response format")
	}

	var encoded string
	if err := json.Unmarshal(raw, &encoded); err != nil {
		return nil, err
	}
	return decrypt(encoded, consID, secret, timestamp)
}

func decrypt(encoded, consID, secret, timestamp string) ([]byte, error) {
	ciphertext, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, fmt.Errorf("decode ciphertext: %w", err)
	}

	keyMaterial := sha256.Sum256([]byte(consID + secret + timestamp))
	block, err := aes.NewCipher(keyMaterial[:])
	if err != nil {
		return nil, err
	}
	if len(ciphertext) == 0 || len(ciphertext)%aes.BlockSize != 0 {
		return nil, fmt.Errorf("invalid ciphertext length")
	}

	plain := make([]byte, len(ciphertext))
	cipher.NewCBCDecrypter(block, keyMaterial[:aes.BlockSize]).CryptBlocks(plain, ciphertext)
	plain, err = unpadPKCS7(plain)
	if err != nil {
		return nil, err
	}

	if json.Valid(plain) {
		return plain, nil
	}

	decompressed, err := decompressFromEncodedURIComponent(string(plain), maxDecompressedResponseUnits)
	if err != nil {
		return nil, fmt.Errorf("decompress pcare response: %w", err)
	}
	return []byte(decompressed), nil
}

func unpadPKCS7(data []byte) ([]byte, error) {
	if len(data) == 0 {
		return nil, fmt.Errorf("empty plaintext")
	}
	padding := int(data[len(data)-1])
	if padding == 0 || padding > aes.BlockSize || padding > len(data) {
		return nil, fmt.Errorf("invalid padding")
	}
	for _, value := range data[len(data)-padding:] {
		if int(value) != padding {
			return nil, fmt.Errorf("invalid padding")
		}
	}
	return data[:len(data)-padding], nil
}

func (c *Client) fromCache(noKartu string) (*Participant, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.cache[noKartu]
	if !ok || time.Now().After(entry.expiresAt) {
		if ok {
			delete(c.cache, noKartu)
		}
		return nil, false
	}
	return entry.participant, true
}

func (c *Client) storeCache(noKartu string, participant *Participant) {
	if c.settings.CacheTTL <= 0 {
		return
	}
	now := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	for key, entry := range c.cache {
		if now.After(entry.expiresAt) {
			delete(c.cache, key)
		}
	}
	if _, exists := c.cache[noKartu]; !exists && len(c.cache) >= maxCacheEntries {
		oldestKey := ""
		first := true
		for key, entry := range c.cache {
			if first || entry.expiresAt.Before(c.cache[oldestKey].expiresAt) {
				oldestKey = key
				first = false
			}
		}
		if !first {
			delete(c.cache, oldestKey)
		}
	}
	c.cache[noKartu] = cacheEntry{
		participant: participant,
		expiresAt:   now.Add(c.settings.CacheTTL),
	}
}

func httpErrorDetail(response *http.Response, body []byte) string {
	var env envelope
	if err := json.Unmarshal(body, &env); err == nil {
		if message := strings.TrimSpace(env.MetaData.Message); message != "" {
			return message
		}
	}
	contentType := strings.ToLower(response.Header.Get("Content-Type"))
	if strings.Contains(contentType, "json") {
		return truncate(body, 200)
	}
	return http.StatusText(response.StatusCode)
}

func truncate(value []byte, limit int) string {
	if len(value) <= limit {
		return string(value)
	}
	return string(value[:limit])
}
