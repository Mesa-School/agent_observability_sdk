package record

import (
	"encoding/json"
	"strings"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/internal/spantest"
)

func metadataOf(t *testing.T, scope Scope, change ...func(*Options)) bson.D {
	t.Helper()
	doc := Document(testRecord(func(r *Record) { r.Scope = scope }), testOptions(change...))
	return spantest.Field(t, doc, "metadata").(bson.D)
}

func TestMetadataDescribesTheRequest(t *testing.T) {
	metadata := metadataOf(t, Scope{Request: &Request{
		ID: "r1", Method: "POST", Route: "/chat/{id}", Host: "app.test", HTTPS: true, Protocol: "HTTP/2.0", Referer: "www.app.test",
		IP: "103.21.4.0", Country: "IN", Language: "en-IN,en;q=0.9,hi;q=0.8",
		UserAgent: "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Safari/537.36",
	}})
	device := spantest.Field(t, metadata, "device").(bson.D)
	spantest.AssertField(t, device, "type", "desktop")
	spantest.AssertField(t, device, "os", "Windows")
	spantest.AssertField(t, device, "browser", "Chrome")
	spantest.AssertField(t, device, "browser_version", "143")
	spantest.AssertField(t, device, "languages", bson.A{"en-IN", "en", "hi"})
	if raw := spantest.Field(t, device, "user_agent").(string); !strings.HasPrefix(raw, "Mozilla/5.0 (Windows") {
		t.Errorf("user_agent = %q", raw)
	}
	spantest.AssertNoField(t, device, "model") // a browser on Windows doesn't say
	spantest.AssertField(t, metadata, "network", bson.D{{Key: "ip", Value: "103.21.4.0"}, {Key: "country", Value: "IN"}})
	spantest.AssertField(t, metadata, "request", bson.D{{Key: "id", Value: "r1"}, {Key: "method", Value: "POST"}, {Key: "route", Value: "/chat/{id}"},
		{Key: "host", Value: "app.test"}, {Key: "https", Value: true}, {Key: "protocol", Value: "HTTP/2.0"}, {Key: "referer", Value: "www.app.test"}})
}

func TestMetadataHoldsWhatTheAppSends(t *testing.T) {
	metadata := metadataOf(t, Scope{Client: map[string]any{"timezone": "Asia/Kolkata", "screen": map[string]any{"width": 1920.0}}})
	spantest.AssertField(t, metadata, "client", bson.D{{Key: "screen", Value: bson.D{{Key: "width", Value: int64(1920)}}}, {Key: "timezone", Value: "Asia/Kolkata"}})
	spantest.AssertNoField(t, metadata, "device", "network", "request", "server")

	// A browser can send anything, so it can't fill the database.
	client := spantest.Field(t, metadataOf(t, Scope{Client: map[string]any{"junk": strings.Repeat("x", 100_000)}}), "client").(bson.D)
	spantest.AssertField(t, client, "_truncated", true)
	if data, err := bson.Marshal(client); err != nil || len(data) > 2*maxClientChars {
		t.Errorf("%d bytes are stored; error: %v", len(data), err)
	}
}

func TestMetadataDescribesTheServer(t *testing.T) {
	server := &Server{Host: "web-1", OS: "linux", Arch: "amd64", Go: "1.27.5", Laravel: "v0.3.0", SDK: "v0.1.0"}
	metadata := metadataOf(t, Scope{}, func(cfg *Options) { cfg.Server = server })
	spantest.AssertField(t, metadata, "server", bson.D{{Key: "host", Value: "web-1"}, {Key: "os", Value: "linux"}, {Key: "arch", Value: "amd64"},
		{Key: "go", Value: "1.27.5"}, {Key: "laravel", Value: "v0.3.0"}, {Key: "sdk", Value: "v0.1.0"}})
}

func TestWithoutMetadataThereIsNoBlock(t *testing.T) {
	spantest.AssertNoField(t, Document(testRecord(), testOptions()), "metadata")
}

func TestMetadataWithBrokenTextCanStillBeStored(t *testing.T) {
	metadata := metadataOf(t, Scope{Request: &Request{UserAgent: "bad \xff agent", Language: "\xfe", Referer: "\xff"}, Client: map[string]any{"a": "\xff"}})
	if _, err := bson.Marshal(metadata); err != nil {
		t.Error(err)
	}
	if data, err := bson.MarshalExtJSON(metadata, false, false); err != nil || !json.Valid(data) {
		t.Errorf("%s: %v", data, err)
	}
}
