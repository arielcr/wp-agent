package domain_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/arielcr/wp-agent/internal/domain"
)

func TestKindOf(t *testing.T) {
	te := &domain.ToolError{Kind: domain.KindTimeout, Message: "too slow"}
	assert.Equal(t, domain.KindTimeout, domain.KindOf(te))
	assert.Equal(t, domain.KindTimeout, domain.KindOf(fmt.Errorf("wrap: %w", te)))
	assert.Equal(t, domain.KindFailed, domain.KindOf(errors.New("plain")))
	assert.Equal(t, domain.ErrorKind(""), domain.KindOf(nil))
}

func TestToolErrorMessage(t *testing.T) {
	cause := errors.New("exit 255")
	te := &domain.ToolError{Kind: domain.KindConnectionLost, Message: "ssh dropped", Err: cause}
	assert.Equal(t, "ssh dropped: exit 255", te.Error())
	assert.ErrorIs(t, te, cause)
	assert.Equal(t, "ssh dropped", (&domain.ToolError{Message: "ssh dropped"}).Error())
	sentence := &domain.ToolError{Message: "Could not connect. Try again.", Err: cause}
	assert.Equal(t, "Could not connect. Try again. exit 255", sentence.Error(), "a full sentence is not followed by a colon")
}
