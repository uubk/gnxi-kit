package syslog

import (
	"bytes"
	"errors"
	"fmt"
	"io"
)

// ErrFrame is in the error of a stream whose framing cannot be read.
var ErrFrame = errors.New("syslog: the framing of the stream is not understood")

// maxLengthDigits is the most digits of the length of a counted message.
const maxLengthDigits = 5

// streamBuffer holds a counted message of MaxSize bytes and its length.
const streamBuffer = maxLengthDigits + 1 + MaxSize

// frame is the first message of buf and how many bytes it takes, as
// RFC 6587 frames it: "<length> <message>" for one that starts with a
// digit, else a message that a line feed ends. more tells that buf holds
// no whole message yet; n is then 0. An empty line takes its bytes and
// gives no message. A line is given without its line feed and one carriage
// return before it. With eof, buf is the rest of the stream: an unfinished
// line is a message, an unfinished counted message is none.
func frame(buf []byte, eof bool) (n int, msg []byte, more bool, err error) {
	if len(buf) == 0 {
		return 0, nil, true, nil
	}
	if isDigit(buf[0]) {
		return counted(buf)
	}
	end := bytes.IndexByte(buf, '\n')
	if end > MaxSize || end < 0 && len(buf) > MaxSize {
		return 0, nil, false, fmt.Errorf("a line of more than %d bytes: %w", MaxSize, ErrFrame)
	}
	if end < 0 {
		if eof {
			return len(buf), buf, false, nil
		}
		return 0, nil, true, nil
	}
	line := bytes.TrimSuffix(buf[:end], []byte("\r"))
	if len(line) == 0 {
		return end + 1, nil, false, nil
	}
	return end + 1, line, false, nil
}

// counted frames a message that starts with its length.
func counted(buf []byte) (n int, msg []byte, more bool, err error) {
	if buf[0] == '0' {
		return 0, nil, false, fmt.Errorf("a length that starts with 0: %w", ErrFrame)
	}
	length := 0
	for i, c := range buf {
		switch {
		case c == ' ':
			if length > MaxSize {
				return 0, nil, false, fmt.Errorf("a length of %d bytes, more than %d: %w", length, MaxSize, ErrFrame)
			}
			end := i + 1 + length
			if end > len(buf) {
				return 0, nil, true, nil
			}
			return end, buf[i+1 : end], false, nil
		case isDigit(c) && i < maxLengthDigits:
			length = length*10 + int(c-'0')
		default:
			return 0, nil, false, fmt.Errorf("a length of more than %d digits or followed by %q: %w", maxLengthDigits, c, ErrFrame)
		}
	}
	return 0, nil, true, nil
}

func isDigit(c byte) bool { return '0' <= c && c <= '9' }

// ReadStream delivers RFC 6587 messages until EOF or the first error.
// The bytes are valid only during h. At EOF an unterminated line is
// delivered, but an incomplete octet-counted message is discarded.
func ReadStream(r io.Reader, h func(msg []byte)) error {
	buf := make([]byte, streamBuffer)
	start, end := 0, 0
	for {
		k, readErr := r.Read(buf[end:])
		end += k
		eof := errors.Is(readErr, io.EOF)
		for {
			n, msg, more, err := frame(buf[start:end], eof)
			if err != nil {
				return err
			}
			if more {
				break
			}
			if msg != nil {
				h(msg)
			}
			start += n
		}
		if eof {
			return nil
		}
		if readErr != nil {
			return fmt.Errorf("read a syslog stream: %w", readErr)
		}
		end = copy(buf, buf[start:end])
		start = 0
	}
}
