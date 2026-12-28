package logs

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"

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
func ExtendRedaction(ctx context.Context, encryptor crypto.Encryptor, taskID uuid.UUID, ciphertext []byte, spec api.TaskPayload, credentials ...string) ([]byte, error) {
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
	previousCount := len(values)
	for _, credential := range credentials {
		if credential != "" && !slices.Contains(values, credential) {
			values = append(values, credential)
		}
	}
	if len(ciphertext) > 0 && len(values) == previousCount {
		return ciphertext, nil
	}
	return sealRedactionValues(ctx, encryptor, taskID, values)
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
	patternsByFirstByte map[byte][]string
}

const redactionMarker = "[REDACTED]"

func newRedactor(values []string) *Redactor {
	var patterns []string
	var jsonText strings.Builder
	encoder := json.NewEncoder(&jsonText)
	encoder.SetEscapeHTML(false)
	for _, value := range values {
		if value == "" {
			continue
		}
		// A line record can contain JSON that was printed as plain text.
		encoded, _ := json.Marshal(value)
		if escaped := string(encoded[1 : len(encoded)-1]); escaped != value {
			patterns = append(patterns, escaped)
		}
		jsonText.Reset()
		_ = encoder.Encode(value)
		quoted := jsonText.String()
		escaped := quoted[1 : len(quoted)-2]
		if escaped != value {
			patterns = append(patterns, escaped)
		}
		// Python's default JSON encoder also escapes non-ASCII characters.
		if ascii := asciiJSONText(escaped); ascii != escaped {
			patterns = append(patterns, ascii)
		}
		// Encodings of very short values are likely to match unrelated log text.
		if len(value) >= 8 {
			for _, encoding := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
				patterns = append(patterns, encoding.EncodeToString([]byte(value)))
			}
			patterns = append(patterns, url.QueryEscape(value), url.PathEscape(value))
		}
		// The spool trims and splits process output on newlines before encoding it.
		for _, part := range append([]string{value}, strings.Split(value, "\n")...) {
			if part = strings.TrimSpace(part); part != "" {
				patterns = append(patterns, part)
			}
		}
	}
	if len(patterns) == 0 {
		return &Redactor{}
	}
	// Compaction must preserve markers written when the runner uploaded the log.
	patterns = append(patterns, redactionMarker)
	slices.Sort(patterns)
	patternsByFirstByte := make(map[byte][]string)
	for _, pattern := range slices.Compact(patterns) {
		firstByte := pattern[0]
		patternsByFirstByte[firstByte] = append(patternsByFirstByte[firstByte], pattern)
	}
	return &Redactor{patternsByFirstByte: patternsByFirstByte}
}

func asciiJSONText(escaped string) string {
	first := strings.IndexFunc(escaped, func(r rune) bool { return r >= 0x7f })
	if first == -1 {
		return escaped
	}
	var ascii strings.Builder
	ascii.WriteString(escaped[:first])
	for _, r := range escaped[first:] {
		switch {
		case r < 0x7f:
			ascii.WriteByte(byte(r))
		case r <= 0xffff:
			fmt.Fprintf(&ascii, `\u%04x`, r)
		default:
			high, low := utf16.EncodeRune(r)
			fmt.Fprintf(&ascii, `\u%04x\u%04x`, high, low)
		}
	}
	return ascii.String()
}

// RedactText masks the values recorded for this runner task.
func (r *Redactor) RedactText(text string) string {
	var masked strings.Builder
	coveredEnd := 0
	// A match can start inside the current span and extend beyond it.
	for offset := 0; offset < len(text); offset++ {
		matchEnd := coveredEnd
		for _, pattern := range r.patternsByFirstByte[text[offset]] {
			if end := offset + len(pattern); end > matchEnd && strings.HasPrefix(text[offset:], pattern) {
				matchEnd = end
			}
		}
		if matchEnd == coveredEnd {
			continue
		}
		if offset >= coveredEnd {
			masked.WriteString(text[coveredEnd:offset])
			masked.WriteString(redactionMarker)
		}
		coveredEnd = matchEnd
	}
	if coveredEnd == 0 {
		return text
	}
	masked.WriteString(text[coveredEnd:])
	return masked.String()
}

func (r *Redactor) WriteNDJSON(dst io.Writer, src io.Reader) (int64, error) {
	if len(r.patternsByFirstByte) == 0 {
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
	decoder := json.NewDecoder(bytes.NewReader(line))
	decoder.UseNumber()
	var value any
	if decoder.Decode(&value) != nil || decoder.Decode(new(any)) != io.EOF {
		return []byte(r.RedactText(string(line)))
	}
	encoded, _ := json.Marshal(r.redactValue(value, true))
	return append(encoded, '\n')
}

func (r *Redactor) redactValue(value any, topLevel bool) any {
	switch value := value.(type) {
	case string:
		return r.RedactText(value)
	case json.Number:
		if text := value.String(); r.RedactText(text) != text {
			return redactionMarker
		}
	case []any:
		for i, entry := range value {
			value[i] = r.redactValue(entry, false)
		}
		return value
	case map[string]any:
		maskedObject := make(map[string]any, len(value))
		recordType, _ := value["type"].(string)
		for _, name := range slices.Sorted(maps.Keys(value)) {
			entry := value[name]
			if topLevel && isLogRecordField(recordType, name) {
				maskedObject[name] = r.redactRecordField(name, entry)
				continue
			}
			base := r.RedactText(name)
			maskedName := base
			if base != name {
				for suffix := 2; logFieldExists(value, maskedName) || logFieldExists(maskedObject, maskedName); suffix++ {
					maskedName = base + "_" + strconv.Itoa(suffix)
				}
			}
			maskedObject[maskedName] = r.redactValue(entry, false)
		}
		return maskedObject
	}
	return value
}

func logFieldExists(record map[string]any, name string) bool {
	_, exists := record[name]
	return exists
}

func (r *Redactor) redactRecordField(name string, value any) any {
	if name == "type" || (name == "status" && (value == "passed" || value == "failed")) {
		return value
	}
	if number, ok := value.(json.Number); ok && r.RedactText(number.String()) != number.String() {
		// The runner uses nonnegative integer indexes to link command records.
		if index, err := number.Int64(); name == "index" && err == nil && index >= 0 {
			return number
		}
		// Do not expose a matching number or make the record unreadable to the UI.
		return 0
	}
	return r.redactValue(value, false)
}

func isLogRecordField(recordType, name string) bool {
	switch recordType {
	case "line":
		return name == "type" || name == "text" || name == "index"
	case "cmd_start":
		return name == "type" || name == "text" || name == "index" || name == "kind" || name == "preview" || name == "started_at"
	case "cmd_end":
		return name == "type" || name == "index" || name == "status" || name == "duration_ms"
	case "tool_start":
		return name == "type" || name == "text" || name == "kind" || name == "id" || name == "started_at"
	case "tool_end":
		return name == "type" || name == "kind" || name == "id" || name == "status" || name == "duration_ms"
	}
	return false
}
