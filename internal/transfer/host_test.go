package transfer

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"syscall"
	"testing"
)

type statusTransport func(*http.Request) (*http.Response, error)

func (f statusTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestHostStatusFallback(t *testing.T) {
	const status = `{"version":"0.9.3","permissions":{"audio":true},"details":{"listeners":{"files":true,"desktop":false}}}`
	for _, tt := range []struct {
		name      string
		failure   error
		response  int
		wantPorts []bool
		success   bool
	}{
		{"desktop answers", nil, 200, []bool{true}, true},
		{"desktop link down", &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}, 0, []bool{true, false}, true},
		{"desktop times out", context.DeadlineExceeded, 0, []bool{true, false}, true},
		{"desktop denies status", nil, 401, []bool{true}, false},
		{"wrong certificate", errors.New("certificate does not match the invitation"), 0, []bool{true}, false},
		{"legacy endpoint missing", nil, 404, []bool{true}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			var calls []bool
			err := queryHostStatus(t.Context(), &out, func(ctx context.Context, desktop bool) ([]byte, error) {
				calls = append(calls, desktop)
				c := &http.Client{Transport: statusTransport(func(r *http.Request) (*http.Response, error) {
					if r.Method != "GET" || r.URL.Path != "/v3/host" {
						t.Fatalf("unexpected request: %s %s", r.Method, r.URL)
					}
					if desktop && tt.failure != nil {
						return nil, tt.failure
					}
					w := httptest.NewRecorder()
					if desktop {
						w.WriteHeader(tt.response)
					}
					_, _ = w.WriteString(status)
					return w.Result(), nil
				})}
				return hostStatusAt(ctx, Invite{Endpoint: "127.0.0.1:43135"}, c)
			})
			if !reflect.DeepEqual(calls, tt.wantPorts) || (tt.success && (err != nil || out.String() != status)) ||
				(!tt.success && (err == nil || out.Len() != 0)) {
				t.Fatalf("calls=%v body=%q error=%v", calls, out.String(), err)
			}
		})
	}
}
