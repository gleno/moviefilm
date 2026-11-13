package wave

import (
	"bytes"
	"encoding/binary"
	"time"
)

const (
	sampleRate     = 24000
	bytesPerSample = 2
)

func Silence(length time.Duration) []byte {
	dataSize := uint32(length*sampleRate/time.Second) * bytesPerSample
	var wave bytes.Buffer
	wave.WriteString("RIFF")
	binary.Write(&wave, binary.LittleEndian, 36+dataSize)
	wave.WriteString("WAVEfmt ")
	binary.Write(&wave, binary.LittleEndian, struct {
		FormatSize    uint32
		Format        uint16
		Channels      uint16
		SampleRate    uint32
		ByteRate      uint32
		BlockAlign    uint16
		BitsPerSample uint16
	}{16, 1, 1, sampleRate, sampleRate * bytesPerSample, bytesPerSample, 8 * bytesPerSample})
	wave.WriteString("data")
	binary.Write(&wave, binary.LittleEndian, dataSize)
	wave.Write(make([]byte, dataSize))
	return wave.Bytes()
}
