package realtime

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestOperationsSocketIOPolling(t *testing.T) {
	const origin = "http://localhost:5173"
	server, err := Open(t.Context(), []string{origin}, "access", func(_ context.Context, token string) (string, string, error) {
		if token != "session" {
			t.Errorf("unexpected session token: %q", token)
		}
		return "staff-1", "WAITER", nil
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("/socket.io/", server)
	host := httptest.NewServer(mux)
	t.Cleanup(host.Close)
	t.Cleanup(server.Close)

	client := host.Client()
	client.Timeout = 3 * time.Second
	endpoint := host.URL + "/socket.io/?EIO=4&transport=polling"
	request := func(method, target, from, cookie, body string, wantStatus int) string {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, target, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Origin", from)
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: "access", Value: cookie})
		}
		if body != "" {
			req.Header.Set("Content-Type", "text/plain;charset=UTF-8")
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != wantStatus {
			t.Fatalf("%s returned %d, want %d: %s", method, resp.StatusCode, wantStatus, data)
		}
		if wantStatus == http.StatusOK && (resp.Header.Get("Access-Control-Allow-Origin") != origin || resp.Header.Get("Access-Control-Allow-Credentials") != "true") {
			t.Fatalf("unexpected CORS response headers: %v", resp.Header)
		}
		return string(data)
	}

	connect := func(cookie string) string {
		t.Helper()
		handshake := request(http.MethodGet, endpoint, origin, cookie, "", http.StatusOK)
		var open struct{ SID string }
		if !strings.HasPrefix(handshake, "0") || json.Unmarshal([]byte(handshake[1:]), &open) != nil || open.SID == "" {
			t.Fatalf("invalid Engine.IO open packet: %s", handshake)
		}
		session := endpoint + "&sid=" + url.QueryEscape(open.SID)
		request(http.MethodPost, session, origin, cookie, "40/operations,", http.StatusOK)
		return session
	}

	pollFor := func(session, event string) string {
		t.Helper()
		for range 3 {
			payload := request(http.MethodGet, session, origin, "", "", http.StatusOK)
			for _, packet := range strings.Split(payload, "\x1e") {
				if strings.HasPrefix(packet, "42/operations,[\""+event+"\",") {
					return packet
				}
			}
		}
		t.Fatalf("missing Socket.IO event %s", event)
		return ""
	}

	request(http.MethodGet, endpoint, "https://not-allowed.example", "", "", http.StatusForbidden)
	if got := pollFor(connect(""), "operations.error"); !strings.Contains(got, "No autorizado") {
		t.Fatalf("unexpected rejection packet: %s", got)
	}
	session := connect("session")
	if got := pollFor(session, "operations.ready"); !strings.Contains(got, `"userRole":"WAITER"`) {
		t.Fatalf("unexpected ready packet: %s", got)
	}
	server.Emit("table-map.changed", map[string]any{"tableId": "test"}, "WAITER", "staff-1")
	if got := pollFor(session, "table-map.changed"); !strings.Contains(got, `"tableId":"test"`) || !strings.Contains(got, `"occurredAt":`) {
		t.Fatalf("unexpected event packet: %s", got)
	}
	server.Close()
	request(http.MethodGet, endpoint, origin, "", "", http.StatusServiceUnavailable)
}
