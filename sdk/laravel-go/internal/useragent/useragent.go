// Package useragent reads what a User-Agent header says about a device.
package useragent

import (
	"regexp"
	"strings"
)

// A Device is what could be told from the header. Fields it doesn't tell are
// empty: browsers hide more and more, such as the phone's model in Chrome.
type Device struct {
	Type                    string // desktop, mobile, tablet, bot, program or unknown
	Model                   string
	OS, OSVersion           string
	Browser, BrowserVersion string // or the name of the bot or program
}

var (
	bot     = regexp.MustCompile(`(?i)([\w-]*(?:bot|crawler|spider|slurp))\b(?:/([\d.]+))?`)
	program = regexp.MustCompile(`^([\w.-]+)/(\d[\w.]*)`)
	zeros   = regexp.MustCompile(`^(\d+)(?:\.0)+$`)
	ios     = regexp.MustCompile(`OS (\d+(?:_\d+)*) like Mac OS X`)
	macOS   = regexp.MustCompile(`Mac OS X (\d+(?:[_.]\d+)*)`)
	windows = regexp.MustCompile(`Windows NT (\d+\.\d+)`)
	android = regexp.MustCompile(`Android (\d+(?:\.\d+)*)`)
	// The model follows the version, as in (Linux; Android 15; SM-S928B Build/AP3A; wv).
	androidModel = regexp.MustCompile(`Android [\d.]+; ([^;)]+?)(?: Build/[^;)]*)?(?:; wv)?\)`)
)

// browsers in the order to look for them, because most also claim to be Chrome
// or Safari.
var browsers = []struct{ product, name string }{
	{"Edg", "Edge"}, {"EdgA", "Edge"}, {"EdgiOS", "Edge"}, {"OPR", "Opera"}, {"Vivaldi", "Vivaldi"},
	{"SamsungBrowser", "Samsung Internet"}, {"MiuiBrowser", "Mi Browser"}, {"UCBrowser", "UC Browser"},
	{"FxiOS", "Firefox"}, {"Firefox", "Firefox"}, {"CriOS", "Chrome"}, {"Chrome", "Chrome"}, {"Version", "Safari"},
}

var windowsVersions = map[string]string{"10.0": "10 or 11", "6.3": "8.1", "6.2": "8", "6.1": "7"}

// Parse reads a User-Agent header.
func Parse(header string) Device {
	if header == "" {
		return Device{}
	}
	if m := bot.FindStringSubmatch(header); m != nil && !strings.EqualFold(m[1], "cubot") { // a phone brand
		return Device{Type: "bot", Browser: m[1], BrowserVersion: short(m[2])}
	}
	if !strings.HasPrefix(header, "Mozilla/") {
		if m := program.FindStringSubmatch(header); m != nil {
			return Device{Type: "program", Browser: m[1], BrowserVersion: short(m[2])}
		}
		return Device{Type: "unknown"}
	}

	d := system(header)
	for _, b := range browsers {
		if _, rest, ok := strings.Cut(header, b.product+"/"); ok {
			end := strings.IndexFunc(rest, func(r rune) bool { return r != '.' && (r < '0' || r > '9') })
			if end < 0 {
				end = len(rest)
			}
			d.Browser, d.BrowserVersion = b.name, short(rest[:end])
			break
		}
	}
	return d
}

func system(header string) Device {
	has := func(text string) bool { return strings.Contains(header, text) }
	first := func(pattern *regexp.Regexp) string {
		if m := pattern.FindStringSubmatch(header); m != nil {
			return strings.ReplaceAll(m[1], "_", ".")
		}
		return ""
	}
	switch {
	case has("iPhone"), has("iPod"):
		return Device{Type: "mobile", Model: "iPhone", OS: "iOS", OSVersion: first(ios)}
	case has("iPad"):
		return Device{Type: "tablet", Model: "iPad", OS: "iPadOS", OSVersion: first(ios)}
	case has("Android"):
		d := Device{Type: "tablet", OS: "Android", OSVersion: first(android)}
		if has("Mobile") {
			d.Type = "mobile"
		}
		if m := androidModel.FindStringSubmatch(header); m != nil && m[1] != "K" {
			d.Model = m[1]
		} else if m != nil { // Chrome calls every phone "Android 10; K"
			d.OSVersion = ""
		}
		return d
	case has("Windows NT"):
		version := first(windows)
		if name, ok := windowsVersions[version]; ok {
			version = name
		}
		return Device{Type: "desktop", OS: "Windows", OSVersion: version}
	case has("Macintosh"):
		d := Device{Type: "desktop", Model: "Mac", OS: "macOS", OSVersion: first(macOS)}
		if strings.HasPrefix(d.OSVersion, "10.15") { // what every later version says too
			d.OSVersion = ""
		}
		return d
	case has("CrOS"):
		return Device{Type: "desktop", OS: "ChromeOS"}
	case has("Linux"):
		return Device{Type: "desktop", OS: "Linux"}
	}
	return Device{Type: "unknown"}
}

// short turns 143.0.0.0, which is all that Chrome tells, into 143.
func short(version string) string { return zeros.ReplaceAllString(version, "$1") }
