// Package health is the container health check: each part of the bot writes a
// heartbeat file, and Check fails when one is missing or older than 5 minutes.
package health

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// MaxAge is how old a heartbeat may be, unless MaxAges says otherwise.
const MaxAge = 5 * time.Minute

// MaxAges overrides MaxAge per part. authentik beats from the 5-minute people
// refresh, so it gets room for one missed refresh.
var MaxAges = map[string]time.Duration{"authentik": 11 * time.Minute}

func maxAge(part string) time.Duration {
	if d, ok := MaxAges[part]; ok {
		return d
	}
	return MaxAge
}

// Parts are the heartbeats Check requires.
var Parts = []string{"gateway", "silo", "authentik"}

func path(dataDir, part string) string { return filepath.Join(dataDir, "health", part) }

// Beat records that part was alive at now, in <dataDir>/health/<part>.
func Beat(dataDir, part string, now time.Time) error {
	p := path(dataDir, part)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, []byte(strconv.FormatInt(now.Unix(), 10)), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// Check returns nil when every part beat within MaxAge of now, else an error
// naming the first part that did not.
func Check(dataDir string, now time.Time) error {
	for _, part := range Parts {
		b, err := os.ReadFile(path(dataDir, part))
		if err != nil {
			return fmt.Errorf("health: %s has not beaten", part)
		}
		sec, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
		if err != nil {
			return fmt.Errorf("health: %s heartbeat is unreadable", part)
		}
		if age := now.Sub(time.Unix(sec, 0)); age > maxAge(part) {
			return fmt.Errorf("health: %s last beat %s ago", part, age.Round(time.Second))
		}
	}
	return nil
}
