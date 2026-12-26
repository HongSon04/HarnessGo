package install

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/HongSon04/HarnessGo/v2/internal/config"
)

// ShareWithContainers makes the staged dist readable by the container user it
// is bind-mounted for. On Windows there are no POSIX mode bits to widen, so
// this is a no-op there; on Unix it adds group/other read (and execute for
// directories) like the Python original.
func ShareWithContainers(root string) {
	if os.PathSeparator == '\\' {
		return
	}
	_ = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		mode := info.Mode()
		if mode&os.ModeSymlink != 0 {
			return nil
		}
		extra := os.FileMode(0o044)
		if info.IsDir() || mode&0o100 != 0 {
			extra |= 0o011
		}
		_ = os.Chmod(p, mode|extra)
		return nil
	})
}

// DownloadJobbench installs the JobBench task tree from its public Hugging Face
// dataset repo.
func DownloadJobbench(dryRun bool) error {
	repo := config.JBRepo()
	dest := filepath.Join(repo, "dataset", "main")
	if _, err := os.Stat(filepath.Join(dest, ".harness2-download.json")); err == nil {
		return nil
	}
	if dryRun {
		fmt.Println("Download JobBench/job-bench dataset/** from Hugging Face; record its revision")
		return nil
	}
	if entries, err := os.ReadDir(dest); err == nil && len(entries) > 0 {
		return fmt.Errorf("%s already contains data without a download record; move it aside first", dest)
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(filepath.Dir(dest), "download-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	revision, err := hfDatasetRevision("JobBench/job-bench")
	if err != nil {
		return err
	}
	if err := hfSnapshotDownload("JobBench/job-bench", revision, "dataset", []string{"dataset/**"}, tmp); err != nil {
		return err
	}
	staged := filepath.Join(tmp, "dataset")
	matches, _ := filepath.Glob(filepath.Join(staged, "*", "*", "task_folder", "TASK_INSTRUCTIONS.txt"))
	if len(matches) == 0 {
		return fmt.Errorf("JobBench download did not contain task instructions")
	}
	_ = os.RemoveAll(dest)
	if err := os.Rename(staged, dest); err != nil {
		return err
	}
	rev, _ := json.Marshal(map[string]string{"revision": revision})
	return os.WriteFile(filepath.Join(dest, ".harness2-download.json"), rev, 0o644)
}

// hfDatasetRevision reads the dataset's current revision sha from the public
// Hugging Face API (the Python original used HfApi().dataset_info(...).sha).
func hfDatasetRevision(repoID string) (string, error) {
	resp, err := http.Get("https://huggingface.co/api/datasets/" + repoID)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("huggingface dataset info for %s: HTTP %d", repoID, resp.StatusCode)
	}
	var doc struct {
		SHA string `json:"sha"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		return "", err
	}
	if doc.SHA == "" {
		return "", fmt.Errorf("huggingface dataset info for %s carried no sha", repoID)
	}
	return doc.SHA, nil
}

// hfSnapshotDownload downloads the files of a dataset revision matching the
// allow patterns into localDir (the Python original used snapshot_download).
func hfSnapshotDownload(repoID, revision, repoType string, allow []string, localDir string) error {
	base := "https://huggingface.co/datasets/" + repoID + "/resolve/" + revision + "/"
	// The dataset tree is small and fixed: walk the dataset/ prefix.
	files, err := hfListFiles(repoID, revision, repoType)
	if err != nil {
		return err
	}
	absLocal, err := filepath.Abs(localDir)
	if err != nil {
		return err
	}
	for _, f := range files {
		if !hfAllowed(f, allow) {
			continue
		}
		target := filepath.Join(absLocal, filepath.FromSlash(f))
		absTarget, err := filepath.Abs(target)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(absLocal, absTarget)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return fmt.Errorf("unsafe download path %q", f)
		}
		if err := os.MkdirAll(filepath.Dir(absTarget), 0o755); err != nil {
			return err
		}
		parts := strings.Split(f, "/")
		for i, seg := range parts {
			parts[i] = url.PathEscape(seg)
		}
		resp, err := http.Get(base + strings.Join(parts, "/"))
		if err != nil {
			return err
		}
		if resp.StatusCode != 200 {
			resp.Body.Close()
			return fmt.Errorf("download %s: HTTP %d", f, resp.StatusCode)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			return err
		}
		if err := os.WriteFile(absTarget, body, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// hfListFiles lists the repository tree at a revision.
func hfListFiles(repoID, revision, repoType string) ([]string, error) {
	url := "https://huggingface.co/api/datasets/" + repoID + "/tree/" + revision + "?recursive=true"
	resp, err := http.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("huggingface tree for %s: HTTP %d", repoID, resp.StatusCode)
	}
	var entries []struct {
		Type string `json:"type"`
		Path string `json:"path"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&entries); err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if e.Type == "file" {
			out = append(out, e.Path)
		}
	}
	return out, nil
}

// hfAllowed matches a path against the allow patterns ("dataset/**").
func hfAllowed(p string, allow []string) bool {
	if p == "" || strings.Contains(p, "\\") || strings.HasPrefix(p, "/") {
		return false
	}
	if len(p) >= 2 && p[1] == ':' && ((p[0] >= 'a' && p[0] <= 'z') || (p[0] >= 'A' && p[0] <= 'Z')) {
		return false
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return false
		}
	}
	clean := path.Clean(p)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return false
	}
	for _, pat := range allow {
		if strings.HasSuffix(pat, "/**") {
			head := strings.TrimSuffix(pat, "/**")
			if clean == head || strings.HasPrefix(clean, head+"/") {
				return true
			}
			continue
		}
		if clean == pat {
			return true
		}
	}
	return false
}
