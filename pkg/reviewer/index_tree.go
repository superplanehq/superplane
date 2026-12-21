package reviewer

import (
	"bufio"
	"context"
	"errors"
	"io"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
)

type sourceBlob struct {
	file, oid string
	size      int
}

func indexableSource(file string) bool {
	switch path.Ext(file) {
	case ".go", ".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs", ".mts", ".cts", ".py", ".rb", ".rs", ".java", ".sql", ".proto", ".yaml", ".yml":
	default:
		return false
	}
	if privatePath.MatchString(file) {
		return false
	}
	for part := range strings.SplitSeq(file, "/") {
		switch part {
		case "vendor", ".yarn", "node_modules":
			return false
		}
	}
	return true
}

func (idx *sourceIndex) build() error {
	raw, err := idx.repo.git("ls-tree", "-r", "-l", "-z", idx.repo.head)
	if err != nil {
		return err
	}
	const maxTreeBytes = 100 << 20
	const maxBlobBytes = 512 << 10
	var totalBytes int
	var objects []sourceBlob
	for entry := range strings.SplitSeq(raw, "\x00") {
		metadata, file, ok := strings.Cut(entry, "\t")
		if !ok || !indexableSource(file) {
			continue
		}
		fields := strings.Fields(metadata)
		if len(fields) != 4 || fields[1] != "blob" || !strings.HasPrefix(fields[0], "100") {
			continue
		}
		size, err := strconv.Atoi(fields[3])
		if err != nil || size < 0 {
			return errors.New("invalid Git source blob size")
		}
		objects = append(objects, sourceBlob{file: file, oid: fields[2], size: size})
	}
	// Include changes first when the repository exceeds the scan limit.
	slices.SortStableFunc(objects, func(a, b sourceBlob) int {
		switch {
		case idx.repo.paths[a.file] && !idx.repo.paths[b.file]:
			return -1
		case idx.repo.paths[b.file] && !idx.repo.paths[a.file]:
			return 1
		default:
			return 0
		}
	})
	var requests strings.Builder
	selected := objects[:0]
	for _, object := range objects {
		if object.size > maxBlobBytes || totalBytes+object.size > maxTreeBytes {
			idx.degraded = true
			continue
		}
		requests.WriteString(object.oid)
		requests.WriteByte('\n')
		totalBytes += object.size
		selected = append(selected, object)
	}
	if len(selected) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(idx.repo.ctx, 25*time.Second)
	defer cancel()
	cmd := idx.repo.gitCommand(ctx, "cat-file", "--batch")
	cmd.Stdin = strings.NewReader(requests.String())
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	reader := bufio.NewReader(stdout)
	buf := make([]byte, maxBlobBytes+1)
	for _, object := range selected {
		if err := idx.readBlob(reader, object, buf); err != nil {
			cancel()
			_ = cmd.Wait()
			return err
		}
	}
	return cmd.Wait()
}

func (idx *sourceIndex) readBlob(reader *bufio.Reader, object sourceBlob, buf []byte) error {
	header, err := reader.ReadString('\n')
	if err != nil {
		return err
	}
	fields := strings.Fields(header)
	if len(fields) == 2 && fields[1] == "missing" {
		idx.degraded = true
		return nil
	}
	if len(fields) != 3 || fields[0] != object.oid || fields[1] != "blob" || fields[2] != strconv.Itoa(object.size) {
		return errors.New("unexpected Git source blob")
	}
	if _, err := io.ReadFull(reader, buf[:object.size+1]); err != nil {
		return err
	}
	if buf[object.size] != '\n' {
		return errors.New("invalid Git source blob delimiter")
	}
	idx.addOccurrences(object.file, buf[:object.size])
	return nil
}

func identifierStart(c byte) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

func (idx *sourceIndex) addOccurrences(file string, code []byte) {
	const maxNames = 300000
	const maxOccurrences = 3000000
	line := 1
	for i := 0; i < len(code); {
		if code[i] == '\n' {
			line++
		}
		if !identifierStart(code[i]) {
			i++
			continue
		}
		start := i
		for i++; i < len(code) && (identifierStart(code[i]) || code[i] >= '0' && code[i] <= '9'); i++ {
		}
		if i-start < 2 || i-start > 80 {
			continue
		}
		name := code[start:i]
		hits := idx.hits[string(name)]
		if len(hits) >= 160 || len(hits) > 0 && hits[len(hits)-1] == (location{file: file, line: line}) ||
			len(hits) >= 4 && hits[len(hits)-4].file == file {
			continue
		}
		if idx.occurrences >= maxOccurrences || hits == nil && len(idx.hits) >= maxNames {
			idx.degraded = true
			// Keep the first occurrences usable and recover rare terms on demand.
			return
		}
		// A lookup using the transient byte slice avoids a copy for existing terms.
		idx.hits[string(name)] = append(hits, location{file: file, line: line})
		idx.occurrences++
	}
}
