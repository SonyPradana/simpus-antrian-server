package pcare

import (
	"testing"
	"time"
)

func TestResolveUserKey(t *testing.T) {
	tests := []struct {
		name         string
		explicit     string
		healthcenter string
		legacy       string
		mjkn         string
		want         string
	}{
		{name: "env wins", explicit: "a1", healthcenter: "b2", legacy: "c3", mjkn: "d4", want: "a1"},
		{name: "healthcenter before legacy", healthcenter: "b2", legacy: "c3", mjkn: "d4", want: "b2"},
		{name: "legacy before mjkn", legacy: "c3", mjkn: "d4", want: "c3"},
		{name: "mjkn fallback", mjkn: "d4", want: "d4"},
		{name: "empty stays empty", want: ""},
		{name: "placeholder zero is ignored", explicit: "0", healthcenter: " ", legacy: "  ", mjkn: "0", want: ""},
		{name: "values are trimmed", explicit: "  a1  ", want: "a1"},
		{name: "empty explicit falls through", explicit: "   ", healthcenter: "b2", want: "b2"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := resolveUserKey(tt.explicit, tt.healthcenter, tt.legacy, tt.mjkn); got != tt.want {
				t.Fatalf("resolveUserKey(%q, %q, %q, %q) = %q, want %q", tt.explicit, tt.healthcenter, tt.legacy, tt.mjkn, got, tt.want)
			}
		})
	}
}

func TestStoreCacheBoundsEntries(t *testing.T) {
	client := New(Settings{CacheTTL: time.Hour})
	for i := 0; i < maxCacheEntries+1; i++ {
		client.storeCache(string(rune('A'+i%26))+string(rune(i)), &Participant{NoKartu: "k"})
	}

	client.mu.Lock()
	size := len(client.cache)
	client.mu.Unlock()
	if size != maxCacheEntries {
		t.Fatalf("cache size = %d, want %d", size, maxCacheEntries)
	}
}

func TestStoreCachePurgesExpiredEntries(t *testing.T) {
	client := New(Settings{CacheTTL: time.Hour})
	client.cache["expired"] = cacheEntry{
		participant: &Participant{NoKartu: "expired"},
		expiresAt:   time.Now().Add(-time.Minute),
	}

	client.storeCache("fresh", &Participant{NoKartu: "fresh"})

	client.mu.Lock()
	_, expired := client.cache["expired"]
	_, fresh := client.cache["fresh"]
	client.mu.Unlock()
	if expired {
		t.Fatal("expired cache entry was retained")
	}
	if !fresh {
		t.Fatal("fresh cache entry was not stored")
	}
}
