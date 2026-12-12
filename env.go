package bridge

import "os"

// CachePrefix is the prefix for this environment's cache keys, ending in a
// colon, or "" when the platform sets none: on an environment that is not a
// preview or a clone, and off the platform.
//
// An environment copied from another (a preview, a clone) shares its cache
// store, so its keys need their own prefix to stay apart from the source's.
// The platform sets it as SKE_CACHE_PREFIX; put it in front of every cache
// key the application writes:
//
//	rdb.Set(ctx, bridge.CachePrefix()+"user:42", value, time.Hour)
func CachePrefix() string {
	return os.Getenv("SKE_CACHE_PREFIX")
}

// AppSecret is the secret to sign sessions, cookies and tokens with:
// APP_SECRET, or "" when it is unset (on a developer's machine, unless set
// there).
//
// The platform sets a random one in every new environment, keeping one set
// by hand, and a fresh one in every preview and clone, so what the source
// environment signed is not accepted there. An application should refuse to
// start when it is empty rather than sign with an empty or fixed key.
func AppSecret() string {
	return os.Getenv("APP_SECRET")
}
