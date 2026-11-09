package db

import (
	"context"
	"database/sql"
	"errors"
	"net"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
)

var (
	// ErrDBDown berarti koneksi ke MySQL hilang atau tidak bisa dibuat.
	// Pemanggil boleh menganggap ini gangguan sementara (retryable).
	ErrDBDown = errors.New("database unavailable")
	// ErrDBTimeout berarti query tidak selesai sebelum deadline.
	ErrDBTimeout = errors.New("database timeout")
)

// Open menginisialisasi koneksi DB dengan pool limit dan startup ping.
// Ping sengaja memakai context dari pemanggil supaya kegagalan startup
// tidak menggantung; pemanggil wajib memberi deadline.
func Open(ctx context.Context, dsn string) (*sql.DB, error) {
	conn, err := sql.Open("mysql", dsn)
	if err != nil {
		return nil, classify(err)
	}
	conn.SetMaxOpenConns(10)
	conn.SetMaxIdleConns(5)
	conn.SetConnMaxLifetime(30 * time.Minute)
	conn.SetConnMaxIdleTime(5 * time.Minute)
	if err := conn.PingContext(ctx); err != nil {
		conn.Close()
		return nil, classify(err)
	}
	return conn, nil
}

// OpenWithRetry mencoba membuka koneksi DB sampai attempts kali, dengan jeda
// delay antar percobaan. Dipakai saat startup supaya deploy tahan saat DB
// baru menyala. Mengembalikan error terakhir jika semua percobaan gagal.
func OpenWithRetry(ctx context.Context, dsn string, attempts int, delay time.Duration) (*sql.DB, error) {
	if attempts < 1 {
		attempts = 1
	}
	var lastErr error
	for i := 0; i < attempts; i++ {
		if i > 0 {
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, ctx.Err()
			case <-timer.C:
			}
		}
		conn, err := Open(ctx, dsn)
		if err == nil {
			return conn, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	return nil, lastErr
}

// classify memetakan error driver menjadi sentinel yang stabil.
// Hanya error transport/koneksi yang dianggap retryable.
func classify(err error) error {
	if err == nil {
		return nil
	}
	if isTimeout(err) {
		return wrap(ErrDBTimeout, err)
	}
	if isConnectionError(err) {
		return wrap(ErrDBDown, err)
	}
	return err
}

// Classify adalah versi publik dari classify, untuk dipakai di lapisan
// HTTP/service ketika error driver keluar tanpa dibungkus.
func Classify(err error) error {
	return classify(err)
}

func wrap(sentinel, err error) error {
	if errors.Is(err, sentinel) {
		return err
	}
	return &wrapped{sentinel: sentinel, err: err}
}

type wrapped struct {
	sentinel error
	err      error
}

func (w *wrapped) Error() string { return w.sentinel.Error() + ": " + w.err.Error() }
func (w *wrapped) Unwrap() error { return w.err }
func (w *wrapped) Is(target error) bool {
	return target == w.sentinel || errors.Is(w.err, target)
}

func isTimeout(err error) bool {
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	return errors.Is(err, context.DeadlineExceeded)
}

func isConnectionError(err error) bool {
	if errors.Is(err, mysql.ErrInvalidConn) || errors.Is(err, sql.ErrConnDone) {
		return true
	}
	var mysqlErr *mysql.MySQLError
	if errors.As(err, &mysqlErr) {
		switch mysqlErr.Number {
		case 1053, // server shutdown in progress
			1152, // aborted connection
			1158, // got an error reading communication packets
			1159, // got timeout reading communication packets
			1160, // got an error writing communication packets
			1161, // got timeout writing communication packets
			1213, // deadlock (retryable)
			1205: // lock wait timeout
			return true
		}
		return false
	}
	// Driver mengembalikan error jaringan sebagai error string "dial tcp ...",
	// "connection refused", "broken pipe", atau "connection reset".
	message := strings.ToLower(err.Error())
	for _, needle := range []string{
		"connection refused",
		"connection reset",
		"broken pipe",
		"no such host",
		"network is unreachable",
		"unexpected eof",
		"i/o timeout",
		"bad connection",
	} {
		if strings.Contains(message, needle) {
			return true
		}
	}
	return false
}

// IsUnavailable melaporkan apakah error berarti DB sedang tidak bisa dipakai.
func IsUnavailable(err error) bool {
	return errors.Is(err, ErrDBDown) || errors.Is(err, ErrDBTimeout)
}
