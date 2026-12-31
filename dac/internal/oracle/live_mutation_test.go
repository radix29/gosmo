//go:build livedb

package oracle

import (
	"cmp"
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
	var jobs []job
	seen := map[string]bool{}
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
		for _, m := range muts {
			if !seen[m.String()] {
				seen[m.String()] = true
				jobs = append(jobs, job{m, file})
			}
		}
	}
	var (
		mu      sync.Mutex
		missed  []string
		refused int
		next    = make(chan job)
		wg      sync.WaitGroup
		dir     = t.TempDir()
	)
	for range max(1, runtime.NumCPU()-1) {
		wg.Go(func() {
			for j := range next {
				file := filepath.Join(dir, j.String()+".dacpac")
				err := WriteWithModel(j.file, file, j.Apply(models[j.file]))
				var diff []string
				if err == nil {
					diff, err = tool.PackageDiff(t.Context(), file, j.file)
				}
				os.Remove(file)
				_, isRefusal := errors.AsType[*RefusedError](err)
				mu.Lock()
				switch {
				case isRefusal:
					refused++
				case err != nil:
					t.Errorf("%s: %v", j, err)
				case slices.Equal(diff, baseline[j.file]):
					missed = append(missed, j.String())
					t.Logf("missed: %s (%s in %s)", j, cmp.Or(j.Element, "unnamed"), label(j.file))
				}
				mu.Unlock()
			}
		})
	}
	for _, j := range jobs {
		next <- j
	}
	close(next)
	wg.Wait()
	slices.Sort(missed)
	t.Logf("%d mutations: %d refused, %d missed", len(jobs), refused, len(missed))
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
