package house

import (
	"bytes"
	"errors"
	"io"
)

func readCredential(input io.Reader) (string, error) {
	const maxKey = 4096
	buf, err := io.ReadAll(io.LimitReader(input, maxKey+3))
	defer clear(buf)
	key := bytes.TrimSuffix(bytes.TrimSuffix(buf, []byte("\n")), []byte("\r"))
	if err != nil || len(key) < 10 || len(key) > maxKey || bytes.ContainsAny(key, " \t\r\n\x00") {
		return "", errors.New("the credential pipe did not provide a complete API credential")
	}
	return string(key), nil
}
