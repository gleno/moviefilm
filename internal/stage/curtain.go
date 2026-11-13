package stage

import (
	"encoding/base64"
	"time"
)

const dissolveLength = 500 * time.Millisecond

func (stage *Stage) drawCurtain(picture []byte) error {
	if len(picture) == 0 {
		return nil
	}
	_, err := stage.call("drawCurtain", "data:image/jpeg;base64,"+base64.StdEncoding.EncodeToString(picture))
	return err
}

func (stage *Stage) liftCurtain() error {
	_, err := stage.call("liftCurtain", dissolveLength.Milliseconds())
	return err
}

func (stage *Stage) dropCurtain() error {
	_, err := stage.call("dropCurtain")
	return err
}
