package main

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const defaultWatcherInterval = 1 * time.Second

// experienceFingerprint computes a lightweight snapshot of the experience
// store directory layout without reading record payloads.
func experienceFingerprint(root string) string {
	var b strings.Builder
	rootInfo, err := os.Stat(root)
	if err != nil {
		b.WriteString("root:missing\n")
		return b.String()
	}
	b.WriteString("root:")
	b.WriteString(strconv.FormatInt(rootInfo.ModTime().UnixNano(), 10))
	b.WriteByte('\n')

	idxPath := filepath.Join(root, "INDEX.md")
	if idxInfo, err := os.Stat(idxPath); err == nil {
		b.WriteString("index:")
		b.WriteString(strconv.FormatInt(idxInfo.ModTime().UnixNano(), 10))
		b.WriteByte(':')
		b.WriteString(strconv.FormatInt(idxInfo.Size(), 10))
		b.WriteByte('\n')
	} else {
		b.WriteString("index:missing\n")
	}

	entries, err := os.ReadDir(root)
	if err != nil {
		b.WriteString("dirs:err\n")
		return b.String()
	}
	domains := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			domains = append(domains, entry.Name())
		}
	}
	sort.Strings(domains)
	for _, name := range domains {
		b.WriteString("d:")
		b.WriteString(name)
		recPath := filepath.Join(root, name, "records.json")
		if info, err := os.Stat(recPath); err == nil {
			b.WriteByte(':')
			b.WriteString(strconv.FormatInt(info.ModTime().UnixNano(), 10))
			b.WriteByte(':')
			b.WriteString(strconv.FormatInt(info.Size(), 10))
		} else {
			b.WriteString(":missing")
		}
		b.WriteByte('\n')
	}
	return b.String()
}

// startExperienceWatcher polls root at interval (default 1s when <= 0) and
// invokes onChange whenever the store fingerprint changes after the initial
// snapshot. The returned channel closes once the watcher goroutine exits.
func startExperienceWatcher(ctx context.Context, root string, interval time.Duration, onChange func()) <-chan struct{} {
	done := make(chan struct{})
	if interval <= 0 {
		interval = defaultWatcherInterval
	}
	cleanRoot := strings.TrimSpace(root)
	if cleanRoot == "" {
		close(done)
		return done
	}

	last := experienceFingerprint(cleanRoot)
	go func() {
		defer close(done)
		if ctx == nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		default:
		}
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				cur := experienceFingerprint(cleanRoot)
				if cur != last {
					last = cur
					if onChange != nil {
						onChange()
					}
				}
			}
		}
	}()
	return done
}
