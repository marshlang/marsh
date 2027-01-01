package bundle

import (
	"encoding/binary"
	"fmt"
	"os"
)

// Trailer layout appended to the end of a self-contained Marsh executable:
//
//	[runner executable bytes][bytecode .mrb bytes][uint64 LE length][8-byte magic]
var magic = [8]byte{'M', 'A', 'R', 'S', 'H', 'B', 'N', 'D'}

const trailerSize = 8 + 8

// Write creates a self-contained executable at outPath by appending bytecode
// and a trailer to the runner executable at runnerPath.
func Write(runnerPath, outPath string, bytecodeData []byte) error {
	runner, err := os.ReadFile(runnerPath)
	if err != nil {
		return fmt.Errorf("bundle error: cannot read runner '%s': %w", runnerPath, err)
	}
	f, err := os.OpenFile(outPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return fmt.Errorf("bundle error: cannot create '%s': %w", outPath, err)
	}
	defer f.Close()

	if _, err := f.Write(runner); err != nil {
		return fmt.Errorf("bundle error: write runner: %w", err)
	}
	if _, err := f.Write(bytecodeData); err != nil {
		return fmt.Errorf("bundle error: write bytecode: %w", err)
	}
	var lenBuf [8]byte
	binary.LittleEndian.PutUint64(lenBuf[:], uint64(len(bytecodeData)))
	if _, err := f.Write(lenBuf[:]); err != nil {
		return fmt.Errorf("bundle error: write length: %w", err)
	}
	if _, err := f.Write(magic[:]); err != nil {
		return fmt.Errorf("bundle error: write magic: %w", err)
	}
	return nil
}

// ReadEmbedded checks whether exePath contains an appended Marsh bytecode bundle.
// If found, it returns the raw .mrb bytes and true; otherwise nil and false.
func ReadEmbedded(exePath string) ([]byte, bool, error) {
	f, err := os.Open(exePath)
	if err != nil {
		return nil, false, nil
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil || info.Size() < trailerSize {
		return nil, false, nil
	}

	var trailer [trailerSize]byte
	if _, err := f.ReadAt(trailer[:], info.Size()-trailerSize); err != nil {
		return nil, false, nil
	}
	var gotMagic [8]byte
	copy(gotMagic[:], trailer[8:])
	if gotMagic != magic {
		return nil, false, nil
	}

	dataLen := int64(binary.LittleEndian.Uint64(trailer[:8]))
	if dataLen <= 0 || dataLen > info.Size()-trailerSize {
		return nil, false, fmt.Errorf("bundle error: corrupted embedded bytecode length (%d)", dataLen)
	}
	offset := info.Size() - trailerSize - dataLen
	data := make([]byte, dataLen)
	if _, err := f.ReadAt(data, offset); err != nil {
		return nil, false, fmt.Errorf("bundle error: cannot read embedded bytecode: %w", err)
	}
	return data, true, nil
}
