package agentapi

import (
	"context"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"testing"
)

func serve(t *testing.T, h http.Handler) Client {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "cilium.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: h}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })
	return NewUnix(sock)
}

const endpointJSON = `{"id":42,"spec":{},"status":{"external-identifiers":{"k8s-namespace":"default","k8s-pod-name":"foo-pod"},"labels":{"security-relevant":["k8s:app=foo","reserved:init"]},"networking":{"addressing":[{"ipv4":"10.1.0.5"}]}}}`

func TestEndpoints(t *testing.T) {
	c := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/endpoint":
			io.WriteString(w, "["+endpointJSON+`,{"id":1,"status":{"labels":{"security-relevant":["reserved:host"]}}}]`)
		case "/v1/endpoint/42":
			io.WriteString(w, endpointJSON)
		default:
			http.NotFound(w, r)
		}
	}))
	eps, err := c.Endpoints(context.Background())
	if err != nil || len(eps) != 2 {
		t.Fatalf("Endpoints = %v, %v", eps, err)
	}
	if eps[0].ID != 42 || eps[0].IPv4 != "10.1.0.5" || eps[0].K8sNamespace != "default" || eps[0].K8sPodName != "foo-pod" || !slices.Equal(eps[0].Security, []string{"k8s:app=foo", "reserved:init"}) {
		t.Errorf("endpoint 0 = %+v", eps[0])
	}
	if eps[1].IPv4 != "" {
		t.Errorf("endpoint without addressing has IPv4 %q", eps[1].IPv4)
	}
	if ep, err := c.Endpoint(context.Background(), 42); err != nil || ep.ID != 42 {
		t.Errorf("Endpoint = %+v, %v", ep, err)
	}
	if _, err := c.Endpoint(context.Background(), 9); err == nil {
		t.Error("expected an error for a missing endpoint")
	}
}

func TestPatchLabels(t *testing.T) {
	type captured struct {
		method, path, body string
	}
	got := make(chan captured, 1)
	c := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got <- captured{method: r.Method, path: r.URL.Path, body: string(b)}
		if r.Header.Get("Content-Type") != "application/json" {
			http.Error(w, "bad content type", http.StatusBadRequest)
		}
	}))
	if err := c.PatchLabels(context.Background(), 42, []string{"k8s:app=foo"}); err != nil {
		t.Fatal(err)
	}
	req := <-got
	if req.method != http.MethodPatch || req.path != "/v1/endpoint/42/labels" || req.body != `{"user":["k8s:app=foo"]}` {
		t.Errorf("request = %s %s %s", req.method, req.path, req.body)
	}
}
