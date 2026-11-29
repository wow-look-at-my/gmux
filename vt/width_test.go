package vt

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestTextWidthIsWhereThePrintedTextEnds(t *testing.T) {
	for _, text := range []string{
		"", "plain", "héllo wörld", "é", "日本語", "a😀b", "👨‍👩‍👧", "\x01tab\x7f", "€ ½ Ω",
	} {
		s := New(200, 2, Options{})
		_, err := s.Write([]byte(text))
		assert.NoError(t, err)
		assert.Equal(t, s.Cursor().X, TextWidth(text), "%q", text)
	}
}
