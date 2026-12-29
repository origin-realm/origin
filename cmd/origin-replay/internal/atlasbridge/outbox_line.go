package atlasbridge

import (
	"bufio"
	"errors"
	"io"
)

// OutboxLineLimit includes the newline that closes a source record.
const OutboxLineLimit = 8192

var ErrOversizedOutboxLine = errors.New("atlas: oversized event line")

// OutboxReader gives the bridge and desktop the same bounded line framing.
// Returned bytes are valid until the next read. Length includes every byte
// consumed, even when an oversized record is drained without retaining it.
type OutboxReader struct{ reader *bufio.Reader }

func NewOutboxReader(input io.Reader) *OutboxReader {
	// Hide an incoming *bufio.Reader so NewReaderSize cannot reuse a larger
	// caller-owned buffer and silently raise the event-line limit.
	return &OutboxReader{reader: bufio.NewReaderSize(struct{ io.Reader }{input}, OutboxLineLimit)}
}

func (r *OutboxReader) ReadLine() (line []byte, length int64, err error) {
	line, err = r.reader.ReadSlice('\n')
	length = int64(len(line))
	if err != bufio.ErrBufferFull {
		return line, length, err
	}
	for err == bufio.ErrBufferFull {
		var part []byte
		part, err = r.reader.ReadSlice('\n')
		length += int64(len(part))
	}
	if err == nil {
		err = ErrOversizedOutboxLine
	}
	return nil, length, err
}
