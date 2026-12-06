package bridgelaravel

import (
	"net/url"
	"strings"

	"go.laravel.com"
	"go.laravel.com/middleware"
)

// hostsVariable lists every host the platform's environment answers on,
// comma-separated: its own host, each custom domain (a wildcard as
// "*.example.com") and its provider URL while that is on.
const hostsVariable = "SKE_HOSTS"

// trustPlatformHosts gives the framework's TrustHosts the hosts the
// environment answers on, which are more than APP_URL names: requests on
// the others would otherwise get 400 before routing. APP_URL's host and its
// subdomains stay trusted, as the framework's default trusts them.
//
// It changes a TrustHosts with no hosts of its own only, so an earlier
// package's hosts are kept, and the application's own Middleware option,
// which runs after the packages, still has the last word. Without the list
// it changes nothing.
func trustPlatformHosts(m *laravel.Middleware, skeHosts, appURL string) {
	hosts := platformHosts(skeHosts, appURL)
	if len(hosts) == 0 {
		return
	}
	for _, mw := range m.Global {
		if trust, ok := mw.(middleware.TrustHosts); ok && len(trust.Hosts) == 0 {
			m.Global.Replace(middleware.TrustHosts{Hosts: hosts})
			return
		}
	}
}

// platformHosts is skeHosts' hosts with APP_URL's host and its subdomains,
// as TrustHosts patterns; nil when skeHosts names none.
func platformHosts(skeHosts, appURL string) []string {
	var hosts []string
	for host := range strings.SplitSeq(skeHosts, ",") {
		if host = strings.TrimSpace(host); host != "" {
			hosts = append(hosts, host)
		}
	}
	if len(hosts) == 0 {
		return nil
	}
	if parsed, err := url.Parse(appURL); err == nil && parsed.Hostname() != "" {
		hosts = append(hosts, parsed.Hostname(), "*."+parsed.Hostname())
	}
	return hosts
}
