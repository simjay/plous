package cli

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestCancellationBeforeDispatchDoesNotRunTool(t *testing.T) {
	tools := &fixtureTools{}
	b, err := OpenBridge(t.Context(), tools, "session")
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	request := func(body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", b.URL, strings.NewReader(body))
		r.Header.Set("Authorization", b.Authorization())
		w := httptest.NewRecorder()
		b.ServeHTTP(w, r)
		return w
	}
	request(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":"pending"}}`)
	response := request(`{"jsonrpc":"2.0","id":"pending","method":"tools/call","params":{"name":"history_read","arguments":{}}}`)
	if tools.calls.Load() != 0 || !strings.Contains(response.Body.String(), `"error"`) {
		t.Fatal("cancelled request reached tool execution", response.Body.String(), tools.calls.Load())
	}
	response = request(`{"jsonrpc":"2.0","id":"later","method":"tools/call","params":{"name":"history_read","arguments":{}}}`)
	if tools.calls.Load() != 1 || !strings.Contains(response.Body.String(), `"result"`) {
		t.Fatal("cancellation before dispatch revoked tool access", response.Body.String(), tools.calls.Load())
	}
}

func TestHostedSaturationAllowsPingAndCancellation(t *testing.T) {
	tools := blockingTools{started: make(chan struct{}, maxConcurrentMCPCalls)}
	b, err := OpenBridge(t.Context(), tools, "session")
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	request := func(body string) string {
		r := httptest.NewRequest("POST", b.URL, strings.NewReader(body))
		r.Header.Set("Authorization", b.Authorization())
		w := httptest.NewRecorder()
		b.ServeHTTP(w, r)
		return w.Body.String()
	}
	call := func(id int) string {
		return request(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"read","arguments":{}}}`, id))
	}
	done := make(chan string, maxConcurrentMCPCalls)
	for i := range maxConcurrentMCPCalls {
		go func() { done <- call(i) }()
	}
	for range maxConcurrentMCPCalls {
		select {
		case <-tools.started:
		case <-time.After(3 * time.Second):
			t.Fatal("hosted call did not start")
		}
	}
	controls := make(chan string, 2)
	go func() {
		controls <- call(maxConcurrentMCPCalls)
		controls <- request(`{"jsonrpc":"2.0","id":"ping","method":"ping"}`)
		request(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":0}}`)
	}()
	for _, want := range []string{tooManyCalls, `"result":{}`} {
		select {
		case response := <-controls:
			if !strings.Contains(response, want) {
				t.Fatal(response)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("control request blocked behind tool calls")
		}
	}
	select {
	case response := <-done:
		if !strings.Contains(response, "-32800") || b.ctx.Err() != nil {
			t.Fatal(response)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("hosted cancellation blocked")
	}
}
