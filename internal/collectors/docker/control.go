package docker

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
)

// Control changes containers and engine resources. It is used only by
// internal/actions after the user confirms a preview; collection never
// calls it.
type Control struct {
	resolve func() (Endpoint, error)
}

// NewControl returns a Control for the active Docker context.
func NewControl() *Control { return &Control{resolve: ResolveEndpoint} }

func (c *Control) client() (*client, error) {
	ep, err := c.resolve()
	if err != nil {
		return nil, err
	}
	sock, err := ep.socketPath()
	if err != nil {
		return nil, err
	}
	return newClient(sock), nil
}

// ContainerExists reports whether a container with this exact ID exists.
func (c *Control) ContainerExists(ctx context.Context, id string) (bool, error) {
	cl, err := c.client()
	if err != nil {
		return false, err
	}
	var in struct {
		ID string `json:"Id"`
	}
	if err := cl.get(ctx, "/containers/"+url.PathEscape(id)+"/json", &in); err != nil {
		var status *statusError
		if errors.As(err, &status) && status.code == http.StatusNotFound {
			return false, nil
		}
		return false, err
	}
	return in.ID == id, nil
}

// ContainerOp is start, stop, or restart.
func (c *Control) ContainerOp(ctx context.Context, id, op string) error {
	switch op {
	case "start", "stop", "restart":
	default:
		return fmt.Errorf("unknown container operation %q", op)
	}
	cl, err := c.client()
	if err != nil {
		return err
	}
	return cl.call(ctx, "POST", "/containers/"+url.PathEscape(id)+"/"+op)
}

// RemoveImage deletes an image that no container uses (never forced).
func (c *Control) RemoveImage(ctx context.Context, id string) error {
	cl, err := c.client()
	if err != nil {
		return err
	}
	return cl.call(ctx, "DELETE", "/images/"+url.PathEscape(id))
}

// RemoveVolume deletes an unused volume (never forced).
func (c *Control) RemoveVolume(ctx context.Context, name string) error {
	cl, err := c.client()
	if err != nil {
		return err
	}
	return cl.call(ctx, "DELETE", "/volumes/"+url.PathEscape(name))
}

// PruneBuildCache removes unused build cache.
func (c *Control) PruneBuildCache(ctx context.Context) error {
	cl, err := c.client()
	if err != nil {
		return err
	}
	return cl.call(ctx, "POST", "/build/prune")
}
