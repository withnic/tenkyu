package uncworker

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"unicode/utf8"
)

func readLineLimited(r *bufio.Reader, maxBytes int) ([]byte, error) {
	var buf []byte
	for {
		frag, err := r.ReadSlice('\n')
		// Allow up to 2 trailing CR/LF bytes before stripping and checking maxBytes.
		if len(buf)+len(frag) > maxBytes+2 {
			return nil, ErrLineTooLong
		}
		buf = append(buf, frag...)
		if err == nil {
			break
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if errors.Is(err, io.EOF) {
			if len(buf) == 0 {
				return nil, io.EOF
			}
			return nil, ErrUnexpectedEOF
		}
		return nil, err
	}
	line := bytes.TrimSuffix(buf, []byte{'\n'})
	line = bytes.TrimSuffix(line, []byte{'\r'})
	if len(line) > maxBytes {
		return nil, ErrLineTooLong
	}
	if !utf8.Valid(line) {
		return nil, fmt.Errorf("%w: invalid utf-8", ErrProtocol)
	}
	return line, nil
}

func writeLineLimited(w io.Writer, v any, maxBytes int) error {
	payload, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(payload) > maxBytes {
		return ErrLineTooLong
	}
	line := make([]byte, len(payload)+1)
	copy(line, payload)
	line[len(payload)] = '\n'
	_, err = w.Write(line)
	return err
}
