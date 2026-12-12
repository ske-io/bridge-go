package bridge

import (
	"os"
	"testing"
)

// unsetenv unsets key for one test, restoring it afterwards.
func unsetenv(t *testing.T, key string) {
	t.Helper()
	t.Setenv(key, "")
	_ = os.Unsetenv(key)
}

func TestCachePrefixIsThePlatformsOrEmpty(t *testing.T) {
	onPlatform(t)
	t.Setenv("SKE_CACHE_PREFIX", "shop-preview-12:cache:")
	if got := CachePrefix(); got != "shop-preview-12:cache:" {
		t.Fatalf("CachePrefix() = %q, want the platform's", got)
	}

	offPlatform(t)
	unsetenv(t, "SKE_CACHE_PREFIX")
	if got := CachePrefix(); got != "" {
		t.Fatalf("CachePrefix() = %q unset, want empty", got)
	}

	t.Setenv("SKE_CACHE_PREFIX", "")
	if got := CachePrefix(); got != "" {
		t.Fatalf("CachePrefix() = %q empty, want empty", got)
	}
}

func TestAppSecretIsAppSecretAlsoOffThePlatform(t *testing.T) {
	onPlatform(t)
	t.Setenv("APP_SECRET", "c2VjcmV0LWZvci10aGUtcHJldmlldw==")
	if got := AppSecret(); got != "c2VjcmV0LWZvci10aGUtcHJldmlldw==" {
		t.Fatalf("AppSecret() = %q, want the platform's", got)
	}

	offPlatform(t)
	t.Setenv("APP_SECRET", "set-by-hand-locally")
	if got := AppSecret(); got != "set-by-hand-locally" {
		t.Fatalf("AppSecret() = %q off the platform, want the one set", got)
	}

	unsetenv(t, "APP_SECRET")
	if got := AppSecret(); got != "" {
		t.Fatalf("AppSecret() = %q unset, want empty", got)
	}
}
