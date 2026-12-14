package crtest

import (
	"strings"

	"github.com/pkg/errors"
	"k8s.io/apimachinery/pkg/runtime"
)

// mergeDicts returns the result of merging src into dst. Nested maps are merged recursively, all other values in src
// replace the respective values in dst. A nil value in src removes the respective key from the result. Neither dst
// nor src are modified.
func mergeDicts(dst, src map[string]interface{}) map[string]interface{} {
	result := runtime.DeepCopyJSON(dst)
	if result == nil {
		result = make(map[string]interface{})
	}
	for k, srcVal := range runtime.DeepCopyJSON(src) {
		if srcVal == nil {
			delete(result, k)
			continue
		}
		srcMap, srcIsMap := srcVal.(map[string]interface{})
		dstMap, dstIsMap := result[k].(map[string]interface{})
		if srcIsMap && dstIsMap {
			result[k] = mergeDicts(dstMap, srcMap)
			continue
		}
		result[k] = srcVal
	}
	return result
}

// valuesForKeyPath returns a dictionary that has exactly the single key identified by the dot-separated `keyPath` set
// to `val`.
func valuesForKeyPath(keyPath string, val interface{}) (map[string]interface{}, error) {
	if keyPath == "" {
		return nil, errors.New("empty key path")
	}
	keys := strings.Split(keyPath, ".")

	result := map[string]interface{}{keys[len(keys)-1]: val}
	for i := len(keys) - 2; i >= 0; i-- {
		result = map[string]interface{}{keys[i]: result}
	}
	return result, nil
}
