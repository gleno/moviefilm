package studio

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/fsnotify/fsnotify"
)

const quietBeforeReload = 150 * time.Millisecond

type _Sources struct {
	paths       []string
	fingerprint string
}

func (sources _Sources) isStale() bool { return fingerprintOf(sources.paths) != sources.fingerprint }

func (sources *_Sources) watch(paths []string) {
	known := fingerprintOf(sources.paths)
	sources.paths = paths
	if known == sources.fingerprint {
		sources.fingerprint = fingerprintOf(paths)
	}
}

func fingerprintOf(paths []string) string {
	fingerprint := ""
	for _, path := range paths {
		described, err := os.Stat(path)
		if err != nil {
			fingerprint += path + " gone\n"
			continue
		}
		fingerprint += fmt.Sprintf("%s %d %d\n", path, described.ModTime().UnixNano(), described.Size())
	}
	return fingerprint
}

func (studio *Studio) reloadWhenSourcesChange(ctx context.Context) {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		log.Printf("studio: cannot watch the files: %v", err)
		return
	}
	watched := map[string]bool{}
	settleAndWatch := func() bool {
		paths, err := take(studio.session, func(session *_Session) ([]string, error) { return session.sources.paths, nil })
		for _, path := range paths {
			if directory := filepath.Dir(path); !watched[directory] && watcher.Add(directory) == nil {
				watched[directory] = true
			}
		}
		return err == nil
	}
	if !settleAndWatch() {
		watcher.Close()
		return
	}
	studio.watcherWait.Add(1)
	go func() {
		defer studio.watcherWait.Done()
		defer watcher.Close()
		for awaitChangeThenQuiet(ctx, watcher) && settleAndWatch() {
		}
	}()
}

func awaitChangeThenQuiet(ctx context.Context, watcher *fsnotify.Watcher) bool {
	if !awaitFirstChange(ctx, watcher) {
		return false
	}
	quiet := time.NewTimer(quietBeforeReload)
	defer quiet.Stop()
	for {
		select {
		case _, isOpen := <-watcher.Events:
			if !isOpen {
				return false
			}
			quiet.Reset(quietBeforeReload)
		case err, isOpen := <-watcher.Errors:
			if !isOpen {
				return false
			}
			if err != nil {
				log.Printf("studio: watching files: %v", err)
			}
		case <-quiet.C:
			return true
		case <-ctx.Done():
			return false
		}
	}
}

func awaitFirstChange(ctx context.Context, watcher *fsnotify.Watcher) bool {
	for {
		select {
		case _, isOpen := <-watcher.Events:
			return isOpen
		case err, isOpen := <-watcher.Errors:
			if !isOpen {
				return false
			}
			if err != nil {
				log.Printf("studio: watching files: %v", err)
			}
		case <-ctx.Done():
			return false
		}
	}
}
