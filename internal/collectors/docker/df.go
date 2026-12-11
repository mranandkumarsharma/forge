package docker

import "context"

// DiskUsage is the engine's own accounting of image, volume, and build
// cache sizes (GET /system/df). It is slower than other calls, so it is
// used only for on-demand cleanup scans.
type DiskUsage struct {
	Images []struct {
		ID         string   `json:"Id"`
		RepoTags   []string `json:"RepoTags"`
		Size       int64    `json:"Size"`
		SharedSize int64    `json:"SharedSize"`
		Containers int64    `json:"Containers"` // -1 when not computed
	} `json:"Images"`
	Volumes []struct {
		Name      string `json:"Name"`
		UsageData *struct {
			Size     int64 `json:"Size"`
			RefCount int64 `json:"RefCount"`
		} `json:"UsageData"`
	} `json:"Volumes"`
	BuildCache []struct {
		Size   int64 `json:"Size"`
		InUse  bool  `json:"InUse"`
		Shared bool  `json:"Shared"`
	} `json:"BuildCache"`
}

// DiskUsage reads /system/df (read-only).
func (c *Control) DiskUsage(ctx context.Context) (DiskUsage, error) {
	var d DiskUsage
	cl, err := c.client()
	if err != nil {
		return d, err
	}
	return d, cl.get(ctx, "/system/df", &d)
}
