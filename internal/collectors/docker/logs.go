package docker

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"

	"github.com/mranandkumarsharma/forge/internal/output"
)

// ContainerLogs returns the last lines of a container's output (read-only).
func (c *Control) ContainerLogs(ctx context.Context, id string, tail int) (string, error) {
	cl, err := c.client()
	if err != nil {
		return "", err
	}
	q := url.Values{"stdout": {"1"}, "stderr": {"1"}, "tail": {strconv.Itoa(tail)}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://docker/containers/"+url.PathEscape(id)+"/logs?"+q.Encode(), nil)
	if err != nil {
		return "", err
	}
	resp, err := cl.http.Do(req)
	if err != nil {
		return "", classifyDial(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("container logs: %s: %s", resp.Status, bytes.TrimSpace(b))
	}
	return output.Plain(Demux(b)), nil
}

// Demux decodes Docker's multiplexed log stream (8-byte frame headers:
// stream, 0, 0, 0, big-endian length). Output from containers with a TTY
// is not multiplexed and is returned as is.
func Demux(b []byte) string {
	var out bytes.Buffer
	framed := false
	for len(b) >= 8 && b[0] <= 2 && b[1] == 0 && b[2] == 0 && b[3] == 0 {
		n := int(binary.BigEndian.Uint32(b[4:8]))
		end := min(8+n, len(b)) // the last frame can be cut short
		out.Write(b[8:end])
		b, framed = b[end:], true
	}
	if !framed {
		return string(b)
	}
	return out.String() // what is left is part of a header
}
