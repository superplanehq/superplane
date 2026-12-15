package logs

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/runners/api"
)

func SealRedaction(ctx context.Context, encryptor crypto.Encryptor, taskID uuid.UUID, payload []byte) ([]byte, error) {
	var spec api.TaskPayload
	if json.Unmarshal(payload, &spec) != nil {
		return nil, errors.New("invalid runner task payload")
	}
	values, err := spec.LogSecrets()
	if err != nil {
		return nil, err
	}
	return sealRedactionValues(ctx, encryptor, taskID, values)
}

// ExtendRedaction keeps older credentials because their output may still be in the runner spool.
func ExtendRedaction(ctx context.Context, encryptor crypto.Encryptor, taskID uuid.UUID, ciphertext []byte, spec api.TaskPayload, credential string) ([]byte, error) {
	var values []string
	var err error
	if len(ciphertext) == 0 {
		values, err = spec.LogSecrets()
	} else {
		values, err = openRedactionValues(ctx, encryptor, taskID, ciphertext)
	}
	if err != nil {
		return nil, err
	}
	if len(ciphertext) > 0 && slices.Contains(values, credential) {
		return ciphertext, nil
	}
	return sealRedactionValues(ctx, encryptor, taskID, append(values, credential))
}

func sealRedactionValues(ctx context.Context, encryptor crypto.Encryptor, taskID uuid.UUID, values []string) ([]byte, error) {
	if len(values) == 0 {
		return nil, nil
	}
	encoded, err := json.Marshal(values)
	if err != nil {
		return nil, err
	}
	return encryptor.Encrypt(ctx, encoded, redactionAAD(taskID))
}

func OpenRedaction(ctx context.Context, encryptor crypto.Encryptor, taskID uuid.UUID, ciphertext []byte) (*Redactor, error) {
	if len(ciphertext) == 0 {
		return &Redactor{}, nil
	}
	values, err := openRedactionValues(ctx, encryptor, taskID, ciphertext)
	if err != nil {
		return nil, err
	}
	return newRedactor(values), nil
}

func openRedactionValues(ctx context.Context, encryptor crypto.Encryptor, taskID uuid.UUID, ciphertext []byte) ([]string, error) {
	encoded, err := encryptor.Decrypt(ctx, ciphertext, redactionAAD(taskID))
	if err != nil {
		return nil, err
	}
	var values []string
	if json.Unmarshal(encoded, &values) != nil {
		return nil, errors.New("invalid runner log redaction values")
	}
	return values, nil
}

func redactionAAD(taskID uuid.UUID) []byte { return []byte("runner-log-redaction:" + taskID.String()) }

type Redactor struct {
	replace *strings.Replacer
}

func newRedactor(values []string) *Redactor {
	var patterns []string
	for _, value := range values {
		// The spool trims and splits process output on newlines before encoding it.
		for _, part := range append([]string{value}, strings.Split(value, "\n")...) {
			if part = strings.TrimSpace(part); part != "" {
				patterns = append(patterns, part)
			}
		}
	}
	slices.Sort(patterns)
	patterns = slices.Compact(patterns)
	slices.SortStableFunc(patterns, func(a, b string) int { return len(b) - len(a) })
	if len(patterns) == 0 {
		return &Redactor{}
	}
	pairs := make([]string, 0, len(patterns)*2)
	for _, pattern := range patterns {
		pairs = append(pairs, pattern, "[REDACTED]")
	}
	return &Redactor{replace: strings.NewReplacer(pairs...)}
}

func (r *Redactor) WriteNDJSON(dst io.Writer, src io.Reader) (int64, error) {
	if r.replace == nil {
		return io.Copy(dst, src)
	}
	reader := bufio.NewReader(src)
	var total int64
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			n, writeErr := dst.Write(r.redactLine(line))
			total += int64(n)
			if writeErr != nil {
				return total, writeErr
			}
		}
		if errors.Is(err, io.EOF) {
			return total, nil
		}
		if err != nil {
			return total, err
		}
	}
}

func (r *Redactor) redactLine(line []byte) []byte {
	var record map[string]json.RawMessage
	if json.Unmarshal(line, &record) != nil || record == nil {
		return []byte(r.replace.Replace(string(line)))
	}
	changed := false
	for name, value := range record {
		// The type is fixed protocol metadata, not process output.
		if name == "type" {
			continue
		}
		var text string
		if len(value) > 0 && value[0] == '"' && json.Unmarshal(value, &text) == nil {
			if masked := r.replace.Replace(text); masked != text {
				record[name], _ = json.Marshal(masked)
				changed = true
			}
			continue
		}
		// Unknown structured fields are not part of the log protocol.
		if len(value) > 0 && bytes.ContainsAny(value[:1], "[{") {
			delete(record, name)
			changed = true
		}
	}
	if !changed {
		return line
	}
	encoded, _ := json.Marshal(record)
	return append(encoded, '\n')
}
