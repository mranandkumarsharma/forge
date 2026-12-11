package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"syscall"
	"time"

	"github.com/mranandkumarsharma/forge/internal/domain"
)

// client is a minimal read-only Engine API client over a unix socket. It
// exposes only GET: Forge never mutates the engine.
type client struct {
	http *http.Client
}

func newClient(socket string) *client {
	return &client{http: &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "unix", socket)
			},
			MaxIdleConns:    4,
			IdleConnTimeout: 5 * time.Second,
		},
	}}
}

// maxBody bounds API responses so a misbehaving engine cannot exhaust memory.
const maxBody = 64 << 20

func (c *client) get(ctx context.Context, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://docker"+path, nil)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return classifyDial(err)
	}
	defer resp.Body.Close()
	body := io.LimitReader(resp.Body, maxBody)
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(body, 512))
		return fmt.Errorf("GET %s: %s: %s", path, resp.Status, msg)
	}
	if err := json.NewDecoder(body).Decode(out); err != nil {
		return fmt.Errorf("GET %s: decoding: %w", path, err)
	}
	return nil
}

// classifyDial maps socket errors to domain sentinels.
func classifyDial(err error) error {
	switch {
	case errors.Is(err, os.ErrNotExist), errors.Is(err, syscall.ECONNREFUSED):
		return fmt.Errorf("docker engine not running: %w", domain.ErrUnavailable)
	case errors.Is(err, os.ErrPermission):
		return fmt.Errorf("docker socket: %w", domain.ErrPermissionDenied)
	}
	return err
}
