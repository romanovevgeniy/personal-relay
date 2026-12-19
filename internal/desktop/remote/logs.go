package remote

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Restrict inspection to the running container owned by this profile.
const logsScript = "set -eu\nread -r id\n" + inspectRelease + `
container=$(docker inspect --type container -f '{{.Id}}' "relay-desktop-$id")
release "$container" >/dev/null
docker logs --tail 6 "$container"
`

func (c *Client) ServerLogs(ctx context.Context, id string) ([]string, error) {
	raw, err := c.readDeployment(ctx, id, logsScript)
	if err != nil {
		return nil, err
	}
	return logSummaries(raw), nil
}

// Never forward raw output, URLs, request bodies, or arbitrary terminal text.
func logSummaries(raw string) []string {
	result := []string{}
	for _, line := range strings.Split(raw, "\n") {
		var entry struct {
			Time     time.Time
			Msg      string
			Status   int
			Duration int64 `json:"duration_ms"`
		}
		if json.Unmarshal([]byte(line), &entry) != nil || entry.Time.IsZero() {
			continue
		}
		msg := entry.Msg
		switch msg {
		case "service ready", "service stopped", "configuration invalid", "service stopped unexpectedly":
		case "request":
			msg = fmt.Sprintf("request HTTP %d (%d ms)", entry.Status, entry.Duration)
		default:
			continue
		}
		result = append(result, entry.Time.UTC().Format(time.RFC3339)+" "+msg)
	}
	return result
}
