package bridgelaravel

import "testing"

func TestThePlatformsCachePrefixReplacesTheApplications(t *testing.T) {
	t.Run("a preview or clone", func(t *testing.T) {
		onPlatform(t)
		t.Setenv("SKE_CACHE_PREFIX", "shop-preview-12:cache:")
		app := newApp(t, map[string]string{"CACHE_PREFIX": "shop_cache_"}, laravelOptions())
		if got := app.Config().Cache.Prefix; got != "shop-preview-12:cache:" {
			t.Fatalf("cache prefix %q, want the platform's", got)
		}
	})
	t.Run("an environment without one keeps its own", func(t *testing.T) {
		onPlatform(t)
		t.Setenv("SKE_CACHE_PREFIX", "")
		app := newApp(t, map[string]string{"CACHE_PREFIX": "shop_cache_"}, laravelOptions())
		if got := app.Config().Cache.Prefix; got != "shop_cache_" {
			t.Fatalf("cache prefix %q, want CACHE_PREFIX", got)
		}
	})
	t.Run("off the platform", func(t *testing.T) {
		t.Setenv("SKE_ENVIRONMENT", "")
		t.Setenv("SKE_PROJECT_TYPE", "")
		t.Setenv("SKE_CACHE_PREFIX", "shop-preview-12:cache:")
		app := newApp(t, map[string]string{"CACHE_PREFIX": "shop_cache_"}, laravelOptions())
		if got := app.Config().Cache.Prefix; got != "shop_cache_" {
			t.Fatalf("cache prefix %q, want CACHE_PREFIX", got)
		}
	})
}
