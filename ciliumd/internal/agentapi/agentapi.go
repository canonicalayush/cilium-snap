// Package agentapi is a minimal client for the cilium-agent REST API on its
// unix socket.
package agentapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// DefaultSocket is the cilium-agent API socket.
const DefaultSocket = "/var/run/cilium/cilium.sock"

// Endpoint is the part of an agent endpoint that label sync needs.
type Endpoint struct {
	ID           int64
	IPv4         string   // status.networking.addressing[0].ipv4
	K8sNamespace string   // status.external-identifiers.k8s-namespace
	K8sPodName   string   // status.external-identifiers.k8s-pod-name
	Security     []string // status.labels["security-relevant"]
}

// Client talks to the agent.
type Client interface {
	// Endpoints lists all endpoints (GET /v1/endpoint).
	Endpoints(ctx context.Context) ([]Endpoint, error)
	// Endpoint returns one endpoint (GET /v1/endpoint/{id}).
	Endpoint(ctx context.Context, id int64) (Endpoint, error)
	// PatchLabels sets the user labels of an endpoint (PATCH /v1/endpoint/{id}/labels).
	PatchLabels(ctx context.Context, id int64, user []string) error
}

type unixClient struct {
	http *http.Client
}

// NewUnix returns a Client for the agent API on the unix socket.
func NewUnix(socket string) Client {
	return &unixClient{http: &http.Client{
		Timeout: 30 * time.Second,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", socket)
			},
		},
	}}
}

// wireEndpoint is the subset of the models.Endpoint JSON that is decoded.
type wireEndpoint struct {
	ID     int64 `json:"id"`
	Status struct {
		ExternalIdentifiers struct {
			K8sNamespace string `json:"k8s-namespace"`
			K8sPodName   string `json:"k8s-pod-name"`
			PodName      string `json:"pod-name"`
		} `json:"external-identifiers"`
		Labels struct {
			Security []string `json:"security-relevant"`
		} `json:"labels"`
		Networking struct {
			Addressing []struct {
				IPv4 string `json:"ipv4"`
			} `json:"addressing"`
		} `json:"networking"`
	} `json:"status"`
}

func (w wireEndpoint) endpoint() Endpoint {
	ns := w.Status.ExternalIdentifiers.K8sNamespace
	pod := w.Status.ExternalIdentifiers.K8sPodName
	if (ns == "" || pod == "") && w.Status.ExternalIdentifiers.PodName != "" {
		if pns, ppod, ok := strings.Cut(w.Status.ExternalIdentifiers.PodName, "/"); ok {
			ns, pod = pns, ppod
		}
	}
	e := Endpoint{
		ID:           w.ID,
		K8sNamespace: ns,
		K8sPodName:   pod,
		Security:     w.Status.Labels.Security,
	}
	if len(w.Status.Networking.Addressing) > 0 {
		e.IPv4 = w.Status.Networking.Addressing[0].IPv4
	}
	return e
}

func (c *unixClient) Endpoints(ctx context.Context) ([]Endpoint, error) {
	var wire []wireEndpoint
	if err := c.do(ctx, http.MethodGet, "/v1/endpoint", nil, &wire); err != nil {
		return nil, err
	}
	eps := make([]Endpoint, len(wire))
	for i, w := range wire {
		eps[i] = w.endpoint()
	}
	return eps, nil
}

func (c *unixClient) Endpoint(ctx context.Context, id int64) (Endpoint, error) {
	var wire wireEndpoint
	if err := c.do(ctx, http.MethodGet, "/v1/endpoint/"+strconv.FormatInt(id, 10), nil, &wire); err != nil {
		return Endpoint{}, err
	}
	return wire.endpoint(), nil
}

func (c *unixClient) PatchLabels(ctx context.Context, id int64, user []string) error {
	body, err := json.Marshal(map[string][]string{"user": user})
	if err != nil {
		return err
	}
	return c.do(ctx, http.MethodPatch, "/v1/endpoint/"+strconv.FormatInt(id, 10)+"/labels", body, nil)
}

func (c *unixClient) do(ctx context.Context, method, path string, body []byte, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, "http://localhost"+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("%s %s: %s: %s", method, path, resp.Status, bytes.TrimSpace(msg))
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}
