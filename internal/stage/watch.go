package stage

import (
	"sync"
	"time"

	"github.com/gleno/fault"
	"github.com/mxschmitt/playwright-go"

	"github.com/gleno/moviefilm/internal/film"
)

const watchedQuality = 80

type _Watcher struct {
	picture film.Picture
	lock    sync.Mutex
	first   *playwright.OnFrame
	err     error
}

func (stage *Stage) Watch(picture film.Picture) (func() error, error) {
	watcher := &_Watcher{picture: picture}
	watched := stage.page
	screencast, err := watched.Screencast()
	if err != nil {
		return nil, fault.Wrap(err, "stage: starting to watch")
	}
	err = screencast.Start(playwright.ScreencastStartOptions{
		Quality: playwright.Int(watchedQuality),
		Size:    &playwright.Size{Width: stage.size.Width, Height: stage.size.Height},
		OnFrame: watcher.take,
	})
	if err != nil {
		return nil, fault.Wrap(err, "stage: starting to watch")
	}
	return func() error {
		if watched.IsClosed() {
			return watcher.stop()
		}
		stopErr := screencast.Stop()
		return fault.Coalesce(watcher.stop(), fault.Wrap(stopErr, "stage: ending the watch"))
	}, nil
}

func (watcher *_Watcher) take(taken playwright.OnFrame) {
	watcher.lock.Lock()
	defer watcher.lock.Unlock()
	if watcher.picture == nil || watcher.err != nil {
		return
	}
	if watcher.first == nil {
		watcher.first = &taken
	}
	sinceFirst := time.Duration((taken.Timestamp - watcher.first.Timestamp) * float64(time.Millisecond))
	watcher.err = watcher.picture.WriteFrame(film.Frame{Jpeg: taken.Data, At: sinceFirst})
}

func (watcher *_Watcher) stop() error {
	watcher.lock.Lock()
	defer watcher.lock.Unlock()
	watcher.picture = nil
	return watcher.err
}
