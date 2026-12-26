package zabbix

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func server(t *testing.T, status int, body string, seen *[]string) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if seen != nil {
			*seen = append(*seen, string(raw)+"|"+r.Header.Get("Authorization"))
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(s.Close)
	return s
}

func TestAllowlistBlocksWriteMethodsBeforeSending(t *testing.T) {
	var seen []string
	s := server(t, 200, `{}`, &seen)
	c := New(s.URL, time.Second, ReadOnlyMethods...)
	for _, m := range []string{"host.update", "script.execute", "user.get", "event.get"} {
		if err := c.Do(context.Background(), "t", m, nil, nil); !errors.Is(err, ErrMethodDenied) {
			t.Errorf("%s: got %v, want ErrMethodDenied", m, err)
		}
	}
	err := c.Batch(context.Background(), "t", Call{Method: "host.get"}, Call{Method: "host.delete"})
	if !errors.Is(err, ErrMethodDenied) {
		t.Errorf("batch: got %v", err)
	}
	if len(seen) != 0 {
		t.Fatalf("denied call reached the server: %v", seen)
	}
}

func TestBatchMatchesResponsesByID(t *testing.T) {
	s := server(t, 200, `[{"jsonrpc":"2.0","result":["b"],"id":2},{"jsonrpc":"2.0","result":["a"],"id":1}]`, nil)
	var a, b []string
	err := New(s.URL, time.Second).Batch(context.Background(), "tok",
		Call{Method: "host.get", Out: &a}, Call{Method: "item.get", Out: &b})
	if err != nil {
		t.Fatal(err)
	}
	if a[0] != "a" || b[0] != "b" {
		t.Fatalf("responses crossed: %v %v", a, b)
	}
}

func TestErrorClassification(t *testing.T) {
	cases := []struct {
		name        string
		status      int
		body        string
		session     bool
		unavailable bool
	}{
		{"会话失效", 200, `{"error":{"code":-32602,"message":"Invalid params.","data":"Session terminated, re-login, please."},"id":1}`, true, false},
		{"未授权", 200, `{"error":{"code":-32602,"message":"Invalid params.","data":"Not authorized."},"id":1}`, true, false},
		{"数据库不可用", 200, `{"error":{"code":-32603,"message":"Internal error.","data":"Error connecting to database."},"id":1}`, false, true},
		{"无权调用方法", 200, `{"error":{"code":-32500,"message":"Application error.","data":"No permissions to call \"trend.get\"."},"id":1}`, false, false},
		{"网关错误", 502, `<html>`, false, true},
		{"非 JSON", 200, `<html>`, false, true},
		{"缺少响应", 200, `{"result":[],"id":9}`, false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := server(t, tc.status, tc.body, nil)
			err := New(s.URL, time.Second).Do(context.Background(), "t", "host.get", nil, nil)
			if err == nil {
				t.Fatal("expected error")
			}
			if IsSessionInvalid(err) != tc.session || errors.Is(err, ErrUnavailable) != tc.unavailable {
				t.Fatalf("misclassified: %v", err)
			}
		})
	}
}

func TestTimeoutIsUnavailable(t *testing.T) {
	block := make(chan struct{})
	s := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-block }))
	defer s.Close()
	defer close(block)
	err := New(s.URL, 50*time.Millisecond).Do(context.Background(), "t", "host.get", nil, nil)
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("got %v", err)
	}
}

func TestSingleCallShape(t *testing.T) {
	var seen []string
	s := server(t, 200, `{"result":true,"id":1}`, &seen)
	if err := New(s.URL, time.Second).Do(context.Background(), "", "user.login", map[string]string{"username": "u"}, nil); err != nil {
		t.Fatal(err)
	}
	var req map[string]any
	if err := json.Unmarshal([]byte(seen[0][:len(seen[0])-1]), &req); err != nil {
		t.Fatalf("single call must be an object: %v", err)
	}
	if seen[0][len(seen[0])-1] != '|' {
		t.Fatal("anonymous call must not send Authorization")
	}
}
