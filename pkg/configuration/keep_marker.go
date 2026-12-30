package configuration

import (
	"fmt"
	"reflect"
	"regexp"
	"sort"
)

// KeepMarkerKey is reserved in saved node configuration. A marker is an object,
// so it cannot be confused with a literal string or an explicit clear.
const KeepMarkerKey = "$superplane.keep"

var safeFieldPathSegment = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

func ConfigFieldPath(parent, key string) string {
	if !safeFieldPathSegment.MatchString(key) {
		key = "[field]"
	}
	return parent + "." + key
}

func RejectKeepMarkers(nodeID string, values any) error {
	if path := keepMarkerPath("configuration", reflect.ValueOf(values)); path != "" {
		return UnresolvedKeepMarker(nodeID, path)
	}
	return nil
}

func UnresolvedKeepMarker(nodeID, path string) error {
	return &KeepMarkerError{NodeID: nodeID, Path: path}
}

type KeepMarkerError struct {
	NodeID string
	Path   string
}

func (e *KeepMarkerError) Error() string {
	return fmt.Sprintf("node %q: unresolved saved value at %s", e.NodeID, e.Path)
}

var safeKeepMarkerPath = regexp.MustCompile(`^configuration(\.(?:[a-zA-Z0-9_-]+|\[field\])|\[\d+\])*$`)

func SafeKeepMarkerPath(path string) bool {
	return safeKeepMarkerPath.MatchString(path)
}

func keepMarkerPath(path string, value reflect.Value) string {
	switch value.Kind() {
	case reflect.Interface, reflect.Pointer:
		return keepMarkerPath(path, value.Elem())
	case reflect.Map:
		keys := value.MapKeys()
		sort.Slice(keys, func(i, j int) bool { return fmt.Sprint(keys[i].Interface()) < fmt.Sprint(keys[j].Interface()) })
		for _, key := range keys {
			if key.Kind() == reflect.Interface {
				key = key.Elem()
			}
			if key.Kind() == reflect.String && key.String() == KeepMarkerKey {
				return path
			}
		}
		for _, key := range keys {
			if child := keepMarkerPath(ConfigFieldPath(path, fmt.Sprint(key.Interface())), value.MapIndex(key)); child != "" {
				return child
			}
		}
	case reflect.Array, reflect.Slice:
		for i := range value.Len() {
			if child := keepMarkerPath(fmt.Sprintf("%s[%d]", path, i), value.Index(i)); child != "" {
				return child
			}
		}
	}
	return ""
}
