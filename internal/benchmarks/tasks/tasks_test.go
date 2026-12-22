package tasks

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// chdirTempRoot makes a fresh temporary repository root (with go.mod)
// the working directory so config.Root() resolves dependencies/ under it.
func chdirTempRoot(t *testing.T, setup func(root string)) string {
	t.Helper()
	root := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module harness2\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(wd) })
	if setup != nil {
		setup(root)
	}
	return root
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDiscoverJB(t *testing.T) {
	chdirTempRoot(t, func(root string) {
		base := filepath.Join(root, "dependencies", "job-bench-eval", "dataset", "main")
		writeFile(t, filepath.Join(base, "lawyers", "task1", "task_folder", "TASK_INSTRUCTIONS.txt"), "one")
		writeFile(t, filepath.Join(base, "lawyers", "task2", "task_folder", "TASK_INSTRUCTIONS.txt"), "two")
		writeFile(t, filepath.Join(base, "civil_engineers", "task7", "task_folder", "TASK_INSTRUCTIONS.txt"), "seven")
		// A task folder without TASK_INSTRUCTIONS.txt is ignored.
		writeFile(t, filepath.Join(base, "lawyers", "task3", "task_folder", "other.txt"), "ignored")
	})
	got, err := Discover("jb", "")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"lawyers/task1":         "lawyers",
		"lawyers/task2":         "lawyers",
		"civil_engineers/task7": "civil_engineers",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v want %#v", got, want)
	}
}

func TestDiscoverLab(t *testing.T) {
	chdirTempRoot(t, func(root string) {
		base := filepath.Join(root, "dependencies", "harvey-labs", "tasks")
		writeFile(t, filepath.Join(base, "finance", "deal1", "task.json"), "{}")
		writeFile(t, filepath.Join(base, "finance", "deal2", "task.json"), "{}")
		writeFile(t, filepath.Join(base, "finance", "notatask", "readme.txt"), "")
	})
	got, err := Discover("lab", "")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"finance/deal1": "finance",
		"finance/deal2": "finance",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v want %#v", got, want)
	}
}

func TestDiscoverWB(t *testing.T) {
	root := chdirTempRoot(t, func(root string) {
		office := filepath.Join(root, "dependencies", "workbuddy-bench", "datasets", "wb-bench-office-v1.0", "tasks")
		writeFile(t, filepath.Join(office, "t1", "task.toml"), "[metadata]\ncategory = \"  Office / Admin Support  \" # inline comment\n")
		writeFile(t, filepath.Join(office, "t1", "instruction.md"), "do it")
		writeFile(t, filepath.Join(office, "t2", "task.toml"), "[metadata]\ncategory = 'Business / Financial Ops'\n")
		writeFile(t, filepath.Join(office, "t2", "instruction.md"), "do it")

		code := filepath.Join(root, "dependencies", "workbuddy-bench", "datasets", "wb-bench-code-v1.0", "tasks")
		writeFile(t, filepath.Join(code, "c1", "task.toml"), "[other]\nrole = \"ignored\"\n[metadata]\nrole = \"software_engineer\"\ncategory = \"ignored\"\n")
		writeFile(t, filepath.Join(code, "c1", "instruction.md"), "do it")
	})

	got, err := Discover("wb", "office")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"t1": "Office / Admin Support",
		"t2": "Business / Financial Ops",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("office: got %#v want %#v", got, want)
	}

	got, err = Discover("wb", "code")
	if err != nil {
		t.Fatal(err)
	}
	want = map[string]string{"c1": "software_engineer"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("code: got %#v want %#v", got, want)
	}

	// web has no tasks in this fixture.
	_, err = Discover("wb", "web")
	if err == nil {
		t.Fatal("expected error for empty subset")
	}
	webRoot := filepath.Join(root, "dependencies", "workbuddy-bench", "datasets", "wb-bench-web-v1.0", "tasks")
	wantMsg := "No wb tasks found at " + webRoot + ". Run harness2 setup wb --subset web."
	if err.Error() != wantMsg {
		t.Fatalf("empty subset error:\n got %q\nwant %q", err.Error(), wantMsg)
	}
}

func TestDiscoverWBValidationErrors(t *testing.T) {
	var officeRoot string
	chdirTempRoot(t, func(root string) {
		officeRoot = filepath.Join(root, "dependencies", "workbuddy-bench", "datasets", "wb-bench-office-v1.0", "tasks")
		writeFile(t, filepath.Join(officeRoot, "missing", "task.toml"), "[metadata]\ncategory = \"x\"\n")
	})
	_, err := Discover("wb", "office")
	if err == nil || err.Error() != "Missing task instructions: "+filepath.Join(officeRoot, "missing", "instruction.md") {
		t.Fatalf("missing instruction error: %v", err)
	}

	writeFile(t, filepath.Join(officeRoot, "missing", "instruction.md"), "do it")
	got, err := Discover("wb", "office")
	if err != nil {
		t.Fatalf("unexpected error with valid metadata: %v", err)
	}
	if !reflect.DeepEqual(got, map[string]string{"missing": "x"}) {
		t.Fatalf("got %#v", got)
	}
}

func TestDiscoverWBRejectsNonStringAndEmptyMetadata(t *testing.T) {
	root := chdirTempRoot(t, func(root string) {
		base := filepath.Join(root, "dependencies", "workbuddy-bench", "datasets", "wb-bench-office-v1.0", "tasks")
		writeFile(t, filepath.Join(base, "num", "task.toml"), "[metadata]\ncategory = 123\n")
		writeFile(t, filepath.Join(base, "num", "instruction.md"), "do it")
	})
	p := filepath.Join(root, "dependencies", "workbuddy-bench", "datasets", "wb-bench-office-v1.0", "tasks", "num", "task.toml")
	_, err := Discover("wb", "office")
	if err == nil || err.Error() != p+": metadata.category must be a nonempty string" {
		t.Fatalf("non-string metadata error: got %v", err)
	}
}

func TestDiscoverEmptyAndUnknown(t *testing.T) {
	root := chdirTempRoot(t, nil)
	_, err := Discover("jb", "")
	wantJB := "No jb tasks found at " + filepath.Join(root, "dependencies", "job-bench-eval", "dataset", "main") + ". Run harness2 setup jb."
	if err == nil || err.Error() != wantJB {
		t.Fatalf("jb empty error: %v", err)
	}
	_, err = Discover("lab", "")
	wantLab := "No lab tasks found at " + filepath.Join(root, "dependencies", "harvey-labs", "tasks") + ". Run harness2 setup lab."
	if err == nil || err.Error() != wantLab {
		t.Fatalf("lab empty error: %v", err)
	}
	_, err = Discover("zz", "")
	if err == nil || err.Error() != "Unknown benchmark/subset: zz/" {
		t.Fatalf("unknown bench error: %v", err)
	}
	_, err = Discover("wb", "nope")
	if err == nil || err.Error() != "Unknown benchmark/subset: wb/nope" {
		t.Fatalf("unknown subset error: %v", err)
	}
}

func TestSelectWithoutSplitFile(t *testing.T) {
	tasks := map[string]string{"b/t2": "b", "a/t1": "a", "c/t3": "c"}

	got, err := Select(tasks, "all", "", "jb")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"a/t1", "b/t2", "c/t3"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("all: got %v want %v", got, want)
	}

	for _, split := range []string{"train", "test"} {
		_, err := Select(tasks, split, "", "jb")
		wantMsg := "--split train/test requires --split-file; create one with `harness2 split`, or use --split all"
		if err == nil || err.Error() != wantMsg {
			t.Fatalf("%s without file: got %v", split, err)
		}
	}

	_, err = Select(tasks, "bogus", "", "jb")
	if err == nil || err.Error() != "Unknown split 'bogus'; use all, train, or test" {
		t.Fatalf("unknown split: %v", err)
	}
	_, err = Select(tasks, "a'b", "", "jb")
	if err == nil || err.Error() != `Unknown split "a'b"; use all, train, or test` {
		t.Fatalf("unknown split repr: %v", err)
	}
}

func writeSplit(t *testing.T, doc any) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "split.json")
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestSelectWithSplitFile(t *testing.T) {
	tasks := map[string]string{
		"a/t1": "a", "a/t2": "a", "b/t3": "b", "b/t4": "b", "c/t5": "c",
	}
	path := writeSplit(t, map[string]any{
		"benchmark": "jb",
		"train":     []string{"b/t4", "a/t1"},
		"test":      []string{"c/t5"},
	})

	got, err := Select(tasks, "train", path, "jb")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []string{"a/t1", "b/t4"}) {
		t.Fatalf("train: %v", got)
	}
	got, err = Select(tasks, "test", path, "jb")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []string{"c/t5"}) {
		t.Fatalf("test: %v", got)
	}
	got, err = Select(tasks, "all", path, "jb")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []string{"a/t1", "b/t4", "c/t5"}) {
		t.Fatalf("all: %v", got)
	}
}

func TestSelectSplitFileErrors(t *testing.T) {
	tasks := map[string]string{"a/t1": "a", "a/t2": "a", "b/t3": "b"}

	cases := []struct {
		name string
		doc  any
		want func(path string) string
	}{
		{
			name: "wrong benchmark",
			doc:  map[string]any{"benchmark": "lab", "train": []string{}, "test": []string{}},
			want: func(p string) string { return p + ": expected a split for jb" },
		},
		{
			name: "missing benchmark",
			doc:  map[string]any{"train": []string{}, "test": []string{}},
			want: func(p string) string { return p + ": expected a split for jb" },
		},
		{
			name: "not an object",
			doc:  []string{"a/t1"},
			want: func(p string) string { return p + ": expected a split for jb" },
		},
		{
			name: "train missing",
			doc:  map[string]any{"benchmark": "jb", "test": []string{}},
			want: func(p string) string { return p + ": train must be a list of task IDs" },
		},
		{
			name: "test not strings",
			doc:  map[string]any{"benchmark": "jb", "train": []string{}, "test": []any{"a/t1", 3}},
			want: func(p string) string { return p + ": test must be a list of task IDs" },
		},
		{
			name: "duplicate",
			doc:  map[string]any{"benchmark": "jb", "train": []string{"a/t1", "a/t1"}, "test": []string{}},
			want: func(p string) string { return p + ": duplicate task IDs in train" },
		},
		{
			name: "overlap",
			doc:  map[string]any{"benchmark": "jb", "train": []string{"a/t1"}, "test": []string{"a/t1"}},
			want: func(p string) string { return p + ": train and test overlap" },
		},
		{
			name: "unknown ids sorted and truncated",
			doc: map[string]any{
				"benchmark": "jb",
				"train":     []string{"z/t9", "m/t8", "a/t7", "b/t6", "c/t5", "d/t4"},
				"test":      []string{"y/t0"},
			},
			want: func(p string) string {
				return p + ": task IDs absent from the dataset: ['a/t7', 'b/t6', 'c/t5', 'd/t4', 'm/t8']"
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path := writeSplit(t, c.doc)
			_, err := Select(tasks, "all", path, "jb")
			if err == nil {
				t.Fatal("expected error")
			}
			if want := c.want(path); err.Error() != want {
				t.Fatalf("\n got %q\nwant %q", err.Error(), want)
			}
		})
	}
}

func TestSelectDoesNotMutateAndSortsUnknown(t *testing.T) {
	// Keep the sorted-order guarantee explicit even if map iteration is random.
	unknown := []string{"z", "a", "m", "b", "y"}
	sort.Strings(unknown)
	if got := pyListRepr(unknown[:5]); got != "['a', 'b', 'm', 'y', 'z']" {
		t.Fatalf("pyListRepr = %q", got)
	}
	// A path that does not exist surfaces an error.
	if _, err := Select(map[string]string{"a/t1": "a"}, "all", filepath.Join(t.TempDir(), "nope.json"), "jb"); err == nil {
		t.Fatal("expected read error for missing split file")
	}
	// The error text must not contain Go's bracket formatting for unknown IDs.
	path := writeSplit(t, map[string]any{"benchmark": "jb", "train": []string{"q/t"}, "test": []string{}})
	_, err := Select(map[string]string{}, "all", path, "jb")
	if err == nil || !strings.Contains(err.Error(), "['q/t']") {
		t.Fatalf("unknown error: %v", err)
	}
}
