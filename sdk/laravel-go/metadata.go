package llmtrace

import (
	"net/netip"
	"net/url"
	"os"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"

	"go.laravel.com/web"

	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/internal/record"
)

// collectRequest is the global middleware that notes who sent a request. It
// only copies a few strings: they are read when the span is written. Cookies,
// tokens, the body, the query and the path are never noted.
type collectRequest struct{ fullIP bool }

func (m collectRequest) Handle(r *web.Request, next web.Next) *web.Response {
	header := func(name string, limit int) string { return cut(r.Header.Get(name), limit) }
	s := scopeOf(r)
	s.Request = &record.Request{
		ID: r.ID(), Method: r.Method, Host: cut(r.Hostname(), 255), HTTPS: r.IsSecure(), Protocol: r.Proto,
		IP: ipToStore(r.IP(), m.fullIP), UserAgent: header("User-Agent", 512), Language: header("Accept-Language", 128),
	}
	if referer, err := url.Parse(r.Referer()); err == nil {
		s.Request.Referer = cut(referer.Hostname(), 255)
	}
	// Cloudflare (and with it Laravel Cloud), CloudFront and Vercel add the country.
	for _, name := range []string{"CF-IPCountry", "CloudFront-Viewer-Country", "X-Vercel-IP-Country"} {
		if country := header(name, 3); len(country) == 2 && country != "XX" { // XX: not known
			s.Request.Country = strings.ToUpper(country)
			break
		}
	}
	return next(r.WithContext(withScope(r.Context(), s)))
}

// collectRoute adds the route, which isn't known yet in global middleware.
type collectRoute struct{}

func (collectRoute) Handle(r *web.Request, next web.Next) *web.Response {
	if request := scopeOf(r).Request; request != nil {
		request.Route = r.Route().URI
	}
	return next(r)
}

func cut(s string, limit int) string { return s[:min(len(s), limit)] }

// ipToStore removes the part of an address that tells one household from
// another: the last of four numbers, or everything after an IPv6 /48.
func ipToStore(ip string, full bool) string {
	address, err := netip.ParseAddr(ip)
	if err != nil {
		return ""
	}
	address = address.Unmap().WithZone("")
	if full || address.IsLoopback() {
		return address.String()
	}
	bits := 24
	if address.Is6() {
		bits = 48
	}
	prefix, err := address.Prefix(bits)
	if err != nil {
		return ""
	}
	return prefix.Addr().String()
}

// thisServer describes the process, which doesn't change while it runs.
var thisServer = sync.OnceValue(func() *record.Server {
	s := &record.Server{OS: runtime.GOOS, Arch: runtime.GOARCH, Go: strings.TrimPrefix(runtime.Version(), "go")}
	s.Host, _ = os.Hostname()
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, module := range append(info.Deps, &info.Main) {
			switch module.Path {
			case "go.laravel.com":
				s.Laravel = module.Version
			case "github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go":
				s.SDK = module.Version
			}
		}
	}
	return s
})
