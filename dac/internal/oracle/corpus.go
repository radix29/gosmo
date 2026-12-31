package oracle

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// CorpusBatches reads the batches of a corpus source (testdata/corpus/*.sql)
// that run on a server of the given major version. Batches end at a line GO; a
// batch that holds a line "-- @since N" runs on N and later.
func CorpusBatches(file string, major int) ([]string, error) {
	src, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("oracle: %w", err)
	}
	var out []string
	var batch []string
	since := 0
	flush := func() {
		if s := strings.Join(batch, "\n"); strings.TrimSpace(s) != "" && major >= since {
			out = append(out, s)
		}
		batch, since = nil, 0
	}
	for n, line := range strings.Split(string(src), "\n") {
		if line == "GO" {
			flush()
			continue
		}
		if v, ok := strings.CutPrefix(line, "-- @since "); ok {
			if since, err = strconv.Atoi(v); err != nil {
				// The head comment of a file explains the marker.
				if !strings.HasPrefix(v, "N:") {
					return nil, fmt.Errorf("oracle: %s:%d: %w", file, n+1, err)
				}
				since = 0
			}
			continue
		}
		batch = append(batch, line)
	}
	flush()
	return out, nil
}
