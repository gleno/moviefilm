package sound

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/gleno/fault"

	"github.com/gleno/moviefilm/internal/script"
)

var OverBudget = fault.Sentinel("over the sound budget")

type Budgeted struct {
	synthesizer Synthesizer
	lock        sync.Mutex
	lengthLeft  time.Duration
}

func NewBudgeted(synthesizer Synthesizer, length time.Duration) *Budgeted {
	return &Budgeted{synthesizer: synthesizer, lengthLeft: length}
}

func (budgeted *Budgeted) SynthesizeSound(ctx context.Context, sound script.Sound) (Clip, error) {
	if err := budgeted.spend(time.Duration(sound.Duration)); err != nil {
		return Clip{}, err
	}
	return budgeted.synthesizer.SynthesizeSound(ctx, sound)
}

func (budgeted *Budgeted) spend(length time.Duration) error {
	budgeted.lock.Lock()
	defer budgeted.lock.Unlock()
	if length > budgeted.lengthLeft {
		return fault.From(OverBudget, fmt.Sprintf("the next sound lasts %s and %s are left", length, budgeted.lengthLeft))
	}
	budgeted.lengthLeft -= length
	return nil
}
