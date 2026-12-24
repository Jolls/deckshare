package review

import (
	"encoding/base64"
	"errors"
	"testing"
)

// A group bit outside int32 is malformed, not silently wrapped to a valid one.
func TestDecodeCursor_RejectsOversizedGroupBit(t *testing.T) {
	const rest = ":0:00000000-0000-0000-0000-000000000001"
	encode := func(raw string) string { return base64.RawURLEncoding.EncodeToString([]byte(raw)) }

	if _, err := DecodeCursor(encode("1" + rest)); err != nil {
		t.Fatalf("DecodeCursor with a valid group bit: %v", err)
	}
	if _, err := DecodeCursor(encode("4294967297" + rest)); !errors.Is(err, ErrMalformedCursor) {
		t.Errorf("DecodeCursor with an oversized group bit: err = %v, want ErrMalformedCursor", err)
	}
}
