package speech

import (
	"context"
	"fmt"
	"sync"
	"unicode/utf8"

	"github.com/gleno/fault"

	"github.com/gleno/moviefilm/internal/script"
)

var OverBudget = fault.Sentinel("over the character budget")

type Budgeted struct {
	synthesizer    VoiceSynthesizer
	lock           sync.Mutex
	charactersLeft int
}

func NewBudgeted(synthesizer VoiceSynthesizer, characters int) *Budgeted {
	return &Budgeted{synthesizer: synthesizer, charactersLeft: characters}
}

func (budgeted *Budgeted) SynthesizeVoice(ctx context.Context, voice script.Voice, text string) (Spoken, error) {
	if err := budgeted.spend(utf8.RuneCountInString(text)); err != nil {
		return Spoken{}, err
	}
	return budgeted.synthesizer.SynthesizeVoice(ctx, voice, text)
}

func (budgeted *Budgeted) spend(characters int) error {
	budgeted.lock.Lock()
	defer budgeted.lock.Unlock()
	if characters > budgeted.charactersLeft {
		return fault.From(OverBudget, fmt.Sprintf("the next text has %d characters and %d are left", characters, budgeted.charactersLeft))
	}
	budgeted.charactersLeft -= characters
	return nil
}
