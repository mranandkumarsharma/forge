// Package httpcheck requests expectations' health URLs. Only URLs on this
// Mac are allowed; Forge never makes requests to other hosts.
package httpcheck

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/mranandkumarsharma/forge/internal/domain"
)

// Name is the collector's stable name.
const Name = "http"

// Target is a URL to check.
type Target struct {
	Name string
	URL  string
}

// Local reports whether raw is an http(s) URL on this Mac.
func Local(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return err
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("health url must be http or https")
	}
	switch u.Hostname() {
	case "localhost", "127.0.0.1", "::1":
		return nil
	}
	return fmt.Errorf("health url must point to this Mac (localhost, 127.0.0.1, or ::1)")
}

var client = &http.Client{
	Timeout: 3 * time.Second,
	Transport: &http.Transport{
		Proxy:             nil, // never route local checks through a proxy
		DisableKeepAlives: true,
		DialContext:       (&net.Dialer{Timeout: 2 * time.Second}).DialContext,
	},
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 3 {
			return errors.New("too many redirects")
		}
		return Local(req.URL.String()) // never follow a redirect off this Mac
	},
}

// Check requests every target, four at a time.
func Check(ctx context.Context, targets []Target) ([]domain.HTTPCheck, []domain.Warning, error) {
	out := make([]domain.HTTPCheck, len(targets))
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i, t := range targets {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			out[i] = one(ctx, t)
		}()
	}
	wg.Wait()
	return out, nil, ctx.Err()
}

func one(ctx context.Context, t Target) domain.HTTPCheck {
	c := domain.HTTPCheck{Name: t.Name, URL: t.URL, At: time.Now()}
	if err := Local(t.URL); err != nil {
		c.Error = err.Error()
		return c
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, t.URL, nil)
	if err != nil {
		c.Error = err.Error()
		return c
	}
	req.Header.Set("User-Agent", "forge-healthcheck")
	start := time.Now()
	resp, err := client.Do(req)
	c.LatencyMS = time.Since(start).Milliseconds()
	if err != nil {
		var ne net.Error
		switch {
		case errors.As(err, &ne) && ne.Timeout():
			c.Error = "timed out after 3s"
		default:
			c.Error = err.Error()
		}
		return c
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10)) // bodies are never kept
	c.Status = resp.StatusCode
	return c
}
