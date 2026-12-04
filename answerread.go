package shnsdk

import (
	"fmt"
	"io"
	"net/http"
)

// answerTooLargeError is an answer over its limit. It unwraps to an
// *http.MaxBytesError carrying the limit, as the gateways' own bounded reads
// report a body over theirs, so a caller tells it apart with errors.As.
type answerTooLargeError struct {
	limit int64
	what  string
}

func (e *answerTooLargeError) Error() string {
	return fmt.Sprintf("response body too large: over the %d bytes %s", e.limit, e.what)
}

func (e *answerTooLargeError) Unwrap() error { return &http.MaxBytesError{Limit: e.limit} }

// readAnswer reads rd to its end and returns what it read, reading at most
// limit+1 bytes. An answer over limit is an *answerTooLargeError naming what
// the limit is: never cut at the limit and then misread as whatever the cut
// bytes fail to parse as. Any other read error is returned as it is.
func readAnswer(rd io.Reader, limit int64, what string) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(rd, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, &answerTooLargeError{limit: limit, what: what}
	}
	return b, nil
}
