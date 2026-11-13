package elevenlabs

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gleno/fault"
	"github.com/gleno/ioc"

	"github.com/gleno/moviefilm/internal/script"
	"github.com/gleno/moviefilm/internal/secret"
	"github.com/gleno/moviefilm/internal/sound"
	"github.com/gleno/moviefilm/internal/speech"
)

const (
	address       = "https://api.elevenlabs.io"
	keyName       = "elevenlabs-api-key"
	outputFormat  = "mp3_44100_128"
	answerTimeout = 4 * time.Minute
)

type _ElevenLabs struct{}

func NewVoiceSynthesizer() speech.VoiceSynthesizer { return _ElevenLabs{} }

type _SpeechRequest struct {
	Text         string `json:"text"`
	ModelId      string `json:"model_id"`
	LanguageCode string `json:"language_code,omitempty"`
}

type _SpeechAnswer struct {
	Audio     []byte     `json:"audio_base64"`
	Alignment _Alignment `json:"alignment"`
}

type _Alignment struct {
	Characters []string  `json:"characters"`
	Starts     []float64 `json:"character_start_times_seconds"`
	Ends       []float64 `json:"character_end_times_seconds"`
}

func (_ElevenLabs) SynthesizeVoice(ctx context.Context, voice script.Voice, text string) (speech.Spoken, error) {
	path := "/v1/text-to-speech/" + url.PathEscape(voice.Id) + "/with-timestamps?output_format=" + outputFormat
	posted, err := post(ctx, path, _SpeechRequest{Text: text, ModelId: voice.Model, LanguageCode: voice.Language})
	if err != nil {
		return speech.Spoken{}, err
	}
	var answer _SpeechAnswer
	if err := json.Unmarshal(posted.body, &answer); err != nil {
		return speech.Spoken{}, fault.Wrap(err, "elevenlabs: reading the answer")
	}
	return answer.Alignment.makeSpoken(answer.Audio, text)
}

type _Posted struct {
	body          []byte
	characterCost string
}

func post(ctx context.Context, path string, asked any) (_Posted, error) {
	key, err := ioc.GetProvided[secret.Source](ctx).ReadSecret(ctx, keyName)
	if err != nil {
		return _Posted{}, err
	}
	written, err := json.Marshal(asked)
	if err != nil {
		return _Posted{}, fault.Wrap(err, "elevenlabs: writing the request")
	}
	ctx, cancel := context.WithTimeout(ctx, answerTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, address+path, bytes.NewReader(written))
	if err != nil {
		return _Posted{}, fault.Wrap(err, "elevenlabs: making the request")
	}
	request.Header.Set("xi-api-key", key)
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return _Posted{}, fault.Wrap(err, "elevenlabs: asking")
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return _Posted{}, fault.Wrap(err, "elevenlabs: reading the answer")
	}
	if response.StatusCode != http.StatusOK {
		return _Posted{}, fault.Errorf("elevenlabs: HTTP %d: %.300s", response.StatusCode, body)
	}
	return _Posted{body: body, characterCost: response.Header.Get("character-cost")}, nil
}

func (alignment _Alignment) makeSpoken(audio []byte, text string) (speech.Spoken, error) {
	if strings.Join(alignment.Characters, "") != text || len(alignment.Starts) != len(alignment.Characters) || len(alignment.Ends) != len(alignment.Characters) {
		return speech.Spoken{}, fault.Errorf("elevenlabs: the timed characters are not the text that was sent")
	}
	spoken := speech.Spoken{Clip: sound.Clip{Audio: audio, Format: "mp3"}}
	for index, character := range alignment.Characters {
		for range character {
			spoken.CharacterStarts = append(spoken.CharacterStarts, durationOf(alignment.Starts[index]))
		}
		spoken.Length = durationOf(alignment.Ends[index])
	}
	return spoken, nil
}

func durationOf(seconds float64) time.Duration {
	return time.Duration(seconds * float64(time.Second))
}
