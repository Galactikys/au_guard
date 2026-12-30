package pipeline

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"unicode/utf8"

	"example.org/auguard/internal/events"
)

var (
	ErrLineTooLong   = errors.New("line too long")
	ErrTooManyEvents = errors.New("too many events")
	ErrInvalidJSON   = errors.New("invalid JSON")
	ErrTrailingJSON  = errors.New("trailing JSON")
)

type JSONLSource struct {
	reader                  *bufio.Reader
	maxLineBytes, maxEvents int
	line, count             int
}

func NewJSONLSource(in io.Reader, maxLineBytes, maxEvents int) *JSONLSource {
	return &JSONLSource{reader: bufio.NewReader(in), maxLineBytes: maxLineBytes, maxEvents: maxEvents}
}

// An empty line is invalid. A final nonempty record may omit the LF.
func (s *JSONLSource) readLine() ([]byte, error) {
	var line []byte
	for {
		b, err := s.reader.ReadByte()
		if err == io.EOF && len(line) > 0 {
			if len(line) > s.maxLineBytes {
				return nil, ErrLineTooLong
			}
			return line, nil
		}
		if err != nil {
			return nil, err
		}
		if b == '\n' {
			return bytes.TrimSuffix(line, []byte{'\r'}), nil
		}
		// Allow one extra byte only for a possible CRLF terminator.
		if len(line) > s.maxLineBytes || len(line) == s.maxLineBytes && b != '\r' {
			return nil, ErrLineTooLong
		}
		line = append(line, b)
	}
}

func (s *JSONLSource) Next(ctx context.Context) (events.Event, error) {
	if err := ctx.Err(); err != nil {
		return events.Event{}, err
	}
	line, err := s.readLine()
	if err == io.EOF {
		return events.Event{}, io.EOF
	}
	s.line++
	if err == nil && s.count >= s.maxEvents {
		err = ErrTooManyEvents
	}
	if err == nil {
		var event events.Event
		event, err = decodeEvent(line)
		if err == nil {
			s.count++
			return event, nil
		}
	}
	return events.Event{}, fmt.Errorf("line %d: %w", s.line, err)
}

func decodeEvent(line []byte) (events.Event, error) {
	if !utf8.Valid(line) {
		return events.Event{}, ErrInvalidJSON
	}
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.DisallowUnknownFields()
	var event events.Event
	if err := dec.Decode(&event); err != nil {
		return events.Event{}, ErrInvalidJSON
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return events.Event{}, ErrTrailingJSON
	}
	if err := event.Validate(); err != nil {
		return events.Event{}, fmt.Errorf("%w: %w", ErrRejected, err)
	}
	return event, nil
}

var _ EventSource = (*JSONLSource)(nil)
