//go:build livedb

package oracle

import (
	"errors"
	"flag"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
)

var updateBlindSpots = flag.Bool("update-blind-spots", false, "write testdata/script_blind_spots.txt from what the strict oracle misses")

const blindSpotsFile = "testdata/script_blind_spots.txt"

// TestLiveStrictOracleMutations takes each element and property type of the
// corpus in turn out of a package, and has sqlpackage compare the package with
// the whole one under the strict options. What it does not notice must be
// exactly what testdata/script_blind_spots.txt lists: ModelDiff is the only
// check for those (TestModelDiffNoticesEveryMutation proves it finds them).
//
// It needs sqlpackage but no server, and takes several minutes; run it after a
// new sqlpackage release, a change to the strict options or to the corpus:
//
//	go test -tags livedb ./dac/internal/oracle -run TestLiveStrictOracleMutations -timeout 30m
func TestLiveStrictOracleMutations(t *testing.T) {
	if testing.Short() {
		t.Skip("slow (several minutes), skipped under -short")
	}
	tool, err := FindTool()
	if err != nil {
		t.Skip(err)
	}
	type job struct {
		Mutation
		file string
	}
	// The instances of each type to try, until one is noticed: a property may
	// hold its default, or be of no effect, on one element and not on another.
	const perFile = 3
	var types []string
	jobs := map[string][]job{}
	// The newest version's packages hold what the older ones do, and more.
	files, err := filepath.Glob("../../testdata/packages/17/*.dacpac")
	if err != nil || len(files) == 0 {
		t.Fatalf("no packages: %v", err)
	}
	const project = "../../testdata/packages/projects/shop.dacpac"
	models, baseline := map[string][]byte{}, map[string][]string{}
	for _, file := range append(files, project) {
		if models[file], err = ReadPart(file, "model.xml"); err != nil {
			t.Fatal(err)
		}
		// Unchanged, it must show no difference. A project's package does where
		// a module holds a SQLCMD variable, so a mutation has to add to that.
		if baseline[file], err = tool.PackageDiff(t.Context(), file, file); err != nil || len(baseline[file]) > 0 && file != project {
			t.Fatalf("%s against itself: %v, %v", label(file), baseline[file], err)
		}
		muts, err := Mutations(models[file])
		if err != nil {
			t.Fatal(err)
		}
		for _, group := range muts {
			key := group[0].String()
			if jobs[key] == nil {
				types = append(types, key)
			}
			for _, m := range group[:min(perFile, len(group))] {
				jobs[key] = append(jobs[key], job{m, file})
			}
		}
	}
	var (
		mu      sync.Mutex
		missed  []string
		refused int
		next    = make(chan string)
		wg      sync.WaitGroup
		dir     = t.TempDir()
	)
	for range max(1, runtime.NumCPU()-1) {
		wg.Go(func() {
			for key := range next {
				noticed := false
				for _, j := range jobs[key] {
					file := filepath.Join(dir, key+".dacpac")
					err := WriteWithModel(j.file, file, j.Apply(models[j.file]))
					var diff []string
					if err == nil {
						diff, err = tool.PackageDiff(t.Context(), file, j.file)
					}
					_, isRefusal := errors.AsType[*RefusedError](err)
					if err != nil && !isRefusal {
						t.Errorf("%s: %v", j, err)
					}
					if noticed = err != nil || !slices.Equal(diff, baseline[j.file]); noticed {
						if isRefusal {
							mu.Lock()
							refused++
							mu.Unlock()
						}
						break
					}
				}
				if !noticed {
					mu.Lock()
					missed = append(missed, key)
					mu.Unlock()
				}
			}
		})
	}
	for _, key := range types {
		next <- key
	}
	close(next)
	wg.Wait()
	slices.Sort(missed)
	for _, key := range missed {
		t.Logf("missed: %s (%d tried)", key, len(jobs[key]))
	}
	t.Logf("%d mutations: %d refused, %d missed", len(types), refused, len(missed))
	if *updateBlindSpots {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(blindSpotsFile, []byte(strings.Join(missed, "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	b, err := os.ReadFile(blindSpotsFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range sortedDiff(strings.Fields(string(b)), missed) {
		t.Errorf("blind spots, listed (-) and found (+): %s", d)
	}
}
