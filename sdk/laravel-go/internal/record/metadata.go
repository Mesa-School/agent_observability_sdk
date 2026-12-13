package record

import (
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/internal/useragent"
)

const (
	// maxClientChars limits what an app sends about itself. A browser can send
	// anything, and it is stored with every span.
	maxClientChars = 4000
	maxLanguages   = 10
)

// A Request is what an HTTP request says about who sent it. It is stored with
// the spans of that request, and of the jobs it queued.
type Request struct {
	ID       string `json:"id,omitzero"`
	Method   string `json:"method,omitzero"`
	Route    string `json:"route,omitzero"` // the pattern: a path can hold a token
	Host     string `json:"host,omitzero"`
	HTTPS    bool   `json:"https,omitzero"`
	Protocol string `json:"protocol,omitzero"`
	Referer  string `json:"referer,omitzero"` // only the host, for the same reason

	IP      string `json:"ip,omitzero"`
	Country string `json:"country,omitzero"`

	UserAgent string `json:"user_agent,omitzero"`
	Language  string `json:"language,omitzero"` // the Accept-Language header
}

// A Server is the process that recorded the span.
type Server struct {
	Host, OS, Arch, Go, Laravel, SDK string
}

// fields builds a part of a document, leaving out what is empty.
type fields bson.D

func (f *fields) add(name string, value any) { *f = append(*f, bson.E{Key: name, Value: value}) }

func (f *fields) text(name, value string) {
	if value != "" {
		f.add(name, strings.ToValidUTF8(value, "\uFFFD"))
	}
}

func (f *fields) block(name string, block fields) {
	if len(block) > 0 {
		f.add(name, bson.D(block))
	}
}

// metadata describes who a span was for and where it ran.
func metadata(scope *Scope, cfg *Options) fields {
	var all fields
	if r := scope.Request; r != nil {
		all.block("device", r.device())
		var network, request fields
		network.text("ip", r.IP)
		network.text("country", r.Country)
		all.block("network", network)
		request.text("id", r.ID)
		request.text("method", r.Method)
		request.text("route", r.Route)
		request.text("host", r.Host)
		request.add("https", r.HTTPS)
		request.text("protocol", r.Protocol)
		request.text("referer", r.Referer)
		all.block("request", request)
	}
	if len(scope.Client) > 0 {
		all.add("client", toBSON(content(scope.Client, &Options{MaxFieldChars: maxClientChars})))
	}
	if s := cfg.Server; s != nil {
		var server fields
		server.text("host", s.Host)
		server.text("os", s.OS)
		server.text("arch", s.Arch)
		server.text("go", s.Go)
		server.text("laravel", s.Laravel)
		server.text("sdk", s.SDK)
		all.block("server", server)
	}
	return all
}

func (r *Request) device() fields {
	var device fields
	d := useragent.Parse(r.UserAgent)
	device.text("type", d.Type)
	device.text("model", d.Model)
	device.text("os", d.OS)
	device.text("os_version", d.OSVersion)
	device.text("browser", d.Browser)
	device.text("browser_version", d.BrowserVersion)
	languages := bson.A{}
	for entry := range strings.SplitSeq(strings.ToValidUTF8(r.Language, ""), ",") {
		name, _, _ := strings.Cut(entry, ";") // what follows is how much it is preferred
		if name = strings.TrimSpace(name); name != "" && name != "*" && len(languages) < maxLanguages {
			languages = append(languages, name)
		}
	}
	if len(languages) > 0 {
		device.add("languages", languages)
	}
	device.text("user_agent", r.UserAgent)
	return device
}
