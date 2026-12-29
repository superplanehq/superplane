package cursor

import (
	"encoding/hex"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protowire"
)

func TestCursorStream(t *testing.T) {
	id, upstream := uuid.New(), uuid.New()
	stream := append([]byte{0, 0, 0, 0, 38}, field(1, []byte(id.String()))...)
	parsed, err := ParseStream(stream)
	require.NoError(t, err)
	require.Equal(t, id, parsed)
	_, err = ParseStream(append(stream, 0))
	require.Error(t, err)
	model := Selection{ID: "composer-2.5", Params: []Parameter{{ID: "fast", Value: "true"}}}
	request := append(field(9, model.wire()), field(25, []byte(id.String()))...)
	wrap := func(msg []byte) []byte {
		return append(field(1, []byte(hex.EncodeToString(msg))), field(2, stream[5:])...)
	}
	body := wrap(field(1, request))
	msg, err := ParseAppend(body, "")
	require.NoError(t, err)
	require.True(t, msg.Allows(model))
	require.False(t, msg.Allows(Selection{ID: "other"}))
	require.False(t, msg.Allows(Selection{ID: model.ID}))
	model.MaxMode = true
	require.False(t, msg.Allows(model))
	rewritten, err := ParseAppend(msg.Forward(upstream), "")
	require.NoError(t, err)
	require.Equal(t, upstream, rewritten.ID)
	other := field(9, field(1, []byte("other")))
	for _, invalid := range [][]byte{
		wrap(field(1, append(request, other...))),
		wrap(field(1, append(request, field(18, []byte("override"))...))),
		wrap(append(field(1, request), field(1, request)...)),
		wrap(field(8, nil)), wrap(field(3, nil)), append(body, field(4, nil)...),
		protowire.AppendVarint(append(body, 24), 1),
	} {
		_, err := ParseAppend(invalid, "")
		require.Error(t, err)
	}
	next, err := ParseAppend(append(wrap(field(3, []byte{8, 1})), 24, 1), "")
	require.NoError(t, err)
	require.EqualValues(t, 1, next.Sequence)

	original := uuid.NewString()
	retry := wrap(field(1, append(field(9, model.wire()), field(25, []byte(original))...)))
	_, err = ParseAppend(retry, uuid.NewString())
	require.Error(t, err)
	_, err = ParseAppend(retry, "")
	require.Error(t, err)
}
