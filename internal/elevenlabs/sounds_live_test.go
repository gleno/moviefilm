//go:build live

package elevenlabs

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gleno/ioc"

	"github.com/gleno/moviefilm/internal/keychain"
	"github.com/gleno/moviefilm/internal/script"
	"github.com/gleno/moviefilm/internal/secret"
)

func TestElevenLabsMakesASoundAboutAsLongAsDeclared(test *testing.T) {
	ctx := ioc.WithProvided(test.Context(), ioc.As[secret.Source](keychain.New()))
	knock := script.Sound{Description: "a single short knock on a wooden door", Duration: script.Duration(time.Second)}

	clip, err := NewSoundSynthesizer().SynthesizeSound(ctx, knock)

	if err != nil {
		test.Fatal(err)
	}
	if clip.Format != "mp3" || len(clip.Audio) < 1000 {
		test.Fatalf("the sound is %d bytes of %q", len(clip.Audio), clip.Format)
	}
	path := filepath.Join(test.TempDir(), "knock.mp3")
	if err := os.WriteFile(path, clip.Audio, 0o644); err != nil {
		test.Fatal(err)
	}
	probed, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "format=duration", "-of", "csv=p=0", path).Output()
	if err != nil {
		test.Fatal(err)
	}
	if seconds, _ := strconv.ParseFloat(strings.TrimSpace(string(probed)), 64); seconds < 0.8 || seconds > 1.3 {
		test.Errorf("a sound declared as one second lasts %.2f seconds", seconds)
	}
}
