package useragent

import "testing"

func TestParse(t *testing.T) {
	for _, test := range []struct {
		name, header string
		want         Device
	}{
		{"Chrome on Windows", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Safari/537.36",
			Device{Type: "desktop", OS: "Windows", OSVersion: "10 or 11", Browser: "Chrome", BrowserVersion: "143"}},
		{"Edge on Windows", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Safari/537.36 Edg/143.0.3650.66",
			Device{Type: "desktop", OS: "Windows", OSVersion: "10 or 11", Browser: "Edge", BrowserVersion: "143.0.3650.66"}},
		{"Firefox on Linux", "Mozilla/5.0 (X11; Ubuntu; Linux x86_64; rv:146.0) Gecko/20100101 Firefox/146.0",
			Device{Type: "desktop", OS: "Linux", Browser: "Firefox", BrowserVersion: "146"}},
		{"Safari on a Mac", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/26.1 Safari/605.1.15",
			Device{Type: "desktop", Model: "Mac", OS: "macOS", Browser: "Safari", BrowserVersion: "26.1"}},
		{"Chrome on Android, which hides the phone", "Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Mobile Safari/537.36",
			Device{Type: "mobile", OS: "Android", Browser: "Chrome", BrowserVersion: "143"}},
		{"an app on Android", "Mozilla/5.0 (Linux; Android 15; SM-S928B Build/AP3A.240905.015.A2; wv) AppleWebKit/537.36 (KHTML, like Gecko) Version/4.0 Chrome/142.0.7444.102 Mobile Safari/537.36",
			Device{Type: "mobile", Model: "SM-S928B", OS: "Android", OSVersion: "15", Browser: "Chrome", BrowserVersion: "142.0.7444.102"}},
		{"Samsung Internet on a tablet", "Mozilla/5.0 (Linux; Android 14; SM-X910) AppleWebKit/537.36 (KHTML, like Gecko) SamsungBrowser/28.0 Chrome/130.0.0.0 Safari/537.36",
			Device{Type: "tablet", Model: "SM-X910", OS: "Android", OSVersion: "14", Browser: "Samsung Internet", BrowserVersion: "28"}},
		{"Firefox on Android", "Mozilla/5.0 (Android 15; Mobile; rv:146.0) Gecko/146.0 Firefox/146.0",
			Device{Type: "mobile", OS: "Android", OSVersion: "15", Browser: "Firefox", BrowserVersion: "146"}},
		{"a phone whose brand ends in bot", "Mozilla/5.0 (Linux; Android 13; CUBOT P80) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Mobile Safari/537.36",
			Device{Type: "mobile", Model: "CUBOT P80", OS: "Android", OSVersion: "13", Browser: "Chrome", BrowserVersion: "120"}},
		{"Safari on an iPhone", "Mozilla/5.0 (iPhone; CPU iPhone OS 18_7 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/26.1 Mobile/15E148 Safari/604.1",
			Device{Type: "mobile", Model: "iPhone", OS: "iOS", OSVersion: "18.7", Browser: "Safari", BrowserVersion: "26.1"}},
		{"Chrome on an iPad", "Mozilla/5.0 (iPad; CPU OS 18_2 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) CriOS/143.0.7499.38 Mobile/15E148 Safari/604.1",
			Device{Type: "tablet", Model: "iPad", OS: "iPadOS", OSVersion: "18.2", Browser: "Chrome", BrowserVersion: "143.0.7499.38"}},
		{"a ChromeOS laptop", "Mozilla/5.0 (X11; CrOS x86_64 14541.0.0) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Safari/537.36",
			Device{Type: "desktop", OS: "ChromeOS", Browser: "Chrome", BrowserVersion: "143"}},
		{"a search engine", "Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)", Device{Type: "bot", Browser: "Googlebot", BrowserVersion: "2.1"}},
		{"curl", "curl/8.14.1", Device{Type: "program", Browser: "curl", BrowserVersion: "8.14.1"}},
		{"a Go program", "Go-http-client/2.0", Device{Type: "program", Browser: "Go-http-client", BrowserVersion: "2"}},
		{"an Android app's own client", "okhttp/5.3.0", Device{Type: "program", Browser: "okhttp", BrowserVersion: "5.3.0"}},
		{"Postman", "PostmanRuntime/7.49.1", Device{Type: "program", Browser: "PostmanRuntime", BrowserVersion: "7.49.1"}},
		{"nothing", "", Device{}},
		{"nonsense", "(((;;//", Device{Type: "unknown"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := Parse(test.header); got != test.want {
				t.Errorf("\n got %+v\nwant %+v", got, test.want)
			}
		})
	}
}
