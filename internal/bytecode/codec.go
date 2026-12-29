package bytecode

import (
	"bytes"
	"encoding/gob"
	"fmt"
)

var magicHeader = []byte{'M', 'R', 'S', 'H', 1}

// Encode serializes a compiled bytecode module into the binary .mrb format.
func Encode(m *Module) ([]byte, error) {
	var buf bytes.Buffer
	buf.Write(magicHeader)
	if err := gob.NewEncoder(&buf).Encode(m); err != nil {
		return nil, fmt.Errorf("bytecode encode error: %w", err)
	}
	return buf.Bytes(), nil
}

// Decode deserializes a binary .mrb bytecode module and validates its header.
func Decode(data []byte) (*Module, error) {
	if len(data) < len(magicHeader) || !bytes.Equal(data[:len(magicHeader)-1], magicHeader[:len(magicHeader)-1]) {
		return nil, fmt.Errorf("bytecode decode error: invalid .mrb header")
	}
	if data[len(magicHeader)-1] != magicHeader[len(magicHeader)-1] {
		return nil, fmt.Errorf("bytecode decode error: unsupported .mrb version %d", data[len(magicHeader)-1])
	}
	var m Module
	if err := gob.NewDecoder(bytes.NewReader(data[len(magicHeader):])).Decode(&m); err != nil {
		return nil, fmt.Errorf("bytecode decode error: %w", err)
	}
	return &m, nil
}
