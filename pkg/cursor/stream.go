package cursor

import (
	"bytes"
	"encoding/hex"
	"errors"
	"math"

	"github.com/google/uuid"
	"google.golang.org/protobuf/encoding/protowire"
)

const MaxRequestBytes = 8 << 20
const OriginalRequestIDHeader = "X-Original-Request-Id"

// SDK 1.5.3 uses Connect framing for RunSSE. BidiAppend carries a hex
// AgentClientMessage and a separate BidiRequestId. Accept only this encoding.
var errFrame = errors.New("unsupported Cursor SDK frame")

func field(n protowire.Number, value []byte) []byte {
	return protowire.AppendBytes(protowire.AppendTag(nil, n, protowire.BytesType), value)
}

func StreamBody(id uuid.UUID) []byte {
	return append([]byte{0, 0, 0, 0, 38}, field(1, []byte(id.String()))...)
}

func ParseStream(body []byte) (uuid.UUID, error) {
	if len(body) != 43 {
		return uuid.Nil, errFrame
	}
	id, err := uuid.ParseBytes(body[7:])
	if err != nil || id == uuid.Nil || !bytes.Equal(body, StreamBody(id)) {
		return uuid.Nil, errFrame
	}
	return id, nil
}

type Parameter struct {
	ID    string `json:"id"`
	Value string `json:"value"`
}
type Selection struct {
	ID      string
	MaxMode bool
	Params  []Parameter
}

// Compare the complete canonical RequestedModel. This rejects duplicate IDs,
// alternate credentials, unknown options and unapproved parameter values.
func (m Selection) wire() []byte {
	b := field(1, []byte(m.ID))
	if m.MaxMode {
		b = append(b, 16, 1)
	}
	for _, p := range m.Params {
		pair := append(field(1, []byte(p.ID)), field(2, []byte(p.Value))...)
		b = append(b, field(3, pair)...)
	}
	return b
}

type Append struct {
	ID                    uuid.UUID
	Sequence              int64
	message, model, runID []byte
}

func (a *Append) Allows(m Selection) bool {
	return a.Sequence == 0 && m.ID != "" && bytes.Equal(a.model, m.wire())
}

func (a *Append) Forward(id uuid.UUID) []byte {
	if a.runID != nil {
		copy(a.runID, id.String())
	}
	b := field(1, hex.AppendEncode(nil, a.message))
	b = append(b, field(2, field(1, []byte(id.String())))...)
	if a.Sequence > 0 {
		b = protowire.AppendVarint(append(b, 24), uint64(a.Sequence))
	}
	return b
}

func ParseAppend(body []byte, originalRequestID string) (*Append, error) {
	if len(body) < 1 || body[0] != 10 {
		return nil, errFrame
	}
	raw, n := protowire.ConsumeBytes(body[1:])
	if n < 0 || len(raw) == 0 {
		return nil, errFrame
	}
	rest := body[n+1:]
	if len(rest) < 40 || !bytes.Equal(rest[:4], []byte{18, 38, 10, 36}) {
		return nil, errFrame
	}
	id, err := uuid.ParseBytes(rest[4:40])
	if err != nil || id == uuid.Nil || string(rest[4:40]) != id.String() {
		return nil, errFrame
	}
	a := &Append{ID: id}
	if len(rest) > 40 {
		seq, n := protowire.ConsumeVarint(rest[41:])
		if rest[40] != 24 || n != len(rest)-41 || seq == 0 || seq >= math.MaxInt64 {
			return nil, errFrame
		}
		a.Sequence = int64(seq)
	}
	a.message, err = hex.AppendDecode(nil, raw)
	if err != nil || len(a.message) < 2 {
		return nil, errFrame
	}
	data, n := protowire.ConsumeBytes(a.message[1:])
	if n != len(a.message)-1 {
		return nil, errFrame
	}
	if a.Sequence == 0 {
		if a.message[0] != 10 || !a.readRun(data, originalRequestID) {
			return nil, errFrame
		}
		return a, nil
	}
	switch a.message[0] {
	case 18, 26, 42, 50, 58: // execution, KV, control, interaction, heartbeat
		return a, nil
	}
	return nil, errFrame
}

// Accept only the fields needed for the approved model and SDK run.
// The SDK keeps the original run ID when it retries with a new stream ID.
func (a *Append) readRun(b []byte, originalRequestID string) bool {
	var seen uint64
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 || num > 37 || seen&(1<<num) != 0 {
			return false
		}
		seen |= 1 << num
		b = b[n:]
		switch num {
		case 1, 2, 4, 5, 9, 25:
			v, k := protowire.ConsumeBytes(b)
			if typ != protowire.BytesType || k < 0 {
				return false
			}
			if num == 9 {
				a.model = v
			}
			if num == 25 {
				a.runID = v
			}
			b = b[k:]
		case 34, 37:
			_, k := protowire.ConsumeVarint(b)
			if typ != protowire.VarintType || k < 0 {
				return false
			}
			b = b[k:]
		default:
			return false
		}
	}
	if len(a.model) == 0 {
		return false
	}
	runID := string(a.runID)
	if runID == a.ID.String() {
		return true
	}
	if runID != originalRequestID {
		return false
	}
	original, err := uuid.Parse(runID)
	return err == nil && original != uuid.Nil && original.String() == runID
}
