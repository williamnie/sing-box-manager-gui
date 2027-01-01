package configpatch

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"reflect"
	"regexp"
	"strconv"
	"strings"

	jsonpatch "github.com/evanphx/json-patch/v5"
	"github.com/theory/jsonpath"
)

const MaxBytes = 64 * 1024
const maxCopyBytes = 4 * 1024 * 1024

type Change struct {
	Op          string  `json:"op"`
	Path        string  `json:"path"`
	From        string  `json:"from,omitempty"`
	MatchedPath *string `json:"matched_path,omitempty"`
}

type Patch struct {
	operations jsonpatch.Patch
	selectors  map[int]*jsonpath.Path
	Changes    []Change
}

var pointerPattern = regexp.MustCompile(`^(?:/(?:[^~/]|~[01])*)+$`)
var arrayIndex = regexp.MustCompile(`^(0|[1-9][0-9]*)$`)

func Parse(text string) (Patch, error) {
	if len(text) > MaxBytes {
		return Patch{}, fmt.Errorf("JSON Patch 不能超过 64 KiB")
	}
	if text = strings.TrimSpace(text); text == "" {
		return Patch{}, nil
	}
	var entries []json.RawMessage
	if text[0] != '[' || json.Unmarshal([]byte(text), &entries) != nil {
		return Patch{}, fmt.Errorf("JSON Patch 必须是有效的操作数组")
	}
	if len(entries) > 64 {
		return Patch{}, fmt.Errorf("JSON Patch 最多支持 64 条操作")
	}
	var patch Patch
	for i, entry := range entries {
		operation, err := parseOperation(entry)
		if err != nil {
			return Patch{}, fmt.Errorf("JSON Patch 第 %d 条：%w", i+1, err)
		}
		change := Change{Op: operation.Kind()}
		if expression, exists := operation["select"]; exists {
			selector, err := parseSelection(operation, expression, &change)
			if err != nil {
				return Patch{}, fmt.Errorf("配置补丁第 %d 条：%w", i+1, err)
			}
			if patch.selectors == nil {
				patch.selectors = make(map[int]*jsonpath.Path)
			}
			patch.selectors[i] = selector
			patch.operations = append(patch.operations, operation)
			patch.Changes = append(patch.Changes, change)
			continue
		}
		path, ok := readPointer(operation["path"])
		if !ok {
			return Patch{}, fmt.Errorf("JSON Patch 第 %d 条的 path 必须是有效的 JSON Pointer", i+1)
		}
		change.Path = path
		switch change.Op {
		case "add", "replace", "test":
			if _, ok := operation["value"]; !ok {
				return Patch{}, fmt.Errorf("JSON Patch 第 %d 条缺少 value", i+1)
			}
		case "copy", "move":
			from, ok := readPointer(operation["from"])
			if !ok {
				return Patch{}, fmt.Errorf("JSON Patch 第 %d 条的 from 必须是有效的 JSON Pointer", i+1)
			}
			if change.Op == "move" && strings.HasPrefix(path, from+"/") {
				return Patch{}, fmt.Errorf("JSON Patch 第 %d 条不能移动到自身的子路径", i+1)
			}
			change.From = from
		case "remove":
		default:
			return Patch{}, fmt.Errorf("JSON Patch 第 %d 条使用了未知操作", i+1)
		}
		patch.operations = append(patch.operations, operation)
		patch.Changes = append(patch.Changes, change)
	}
	return patch, nil
}

func parseOperation(raw json.RawMessage) (jsonpatch.Operation, error) {
	if len(raw) == 0 || raw[0] != '{' {
		return nil, fmt.Errorf("操作必须是 JSON 对象")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	_, _ = decoder.Token()
	operation := make(jsonpatch.Operation)
	for decoder.More() {
		key, _ := decoder.Token()
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, fmt.Errorf("操作字段格式无效")
		}
		switch key {
		case "op", "path", "from", "value", "select":
			name := key.(string)
			if _, exists := operation[name]; exists {
				return nil, fmt.Errorf("操作字段 %s 重复", name)
			}
			operation[name] = &value
		}
	}
	return operation, nil
}

func readPointer(raw *json.RawMessage) (string, bool) {
	if raw == nil || len(*raw) == 0 || (*raw)[0] != '"' {
		return "", false
	}
	var path string
	err := json.Unmarshal(*raw, &path)
	return path, err == nil && (path == "" || pointerPattern.MatchString(path))
}

func (p Patch) Apply(base string) (string, error) {
	result, _, err := p.ApplyWithChanges(base)
	return result, err
}

// ApplyWithChanges returns the concrete paths at the time each operation ran.
func (p Patch) ApplyWithChanges(base string) (string, []Change, error) {
	if len(p.operations) == 0 {
		return base, nil, nil
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, []byte(base)); err != nil {
		return "", nil, fmt.Errorf("生成的配置格式无效")
	}
	raw := compact.Bytes()
	changes := append([]Change(nil), p.Changes...)
	result, err := p.apply(raw, changes)
	if err != nil {
		return "", nil, err
	}
	if len(result) == 0 || result[0] != '{' {
		return "", nil, fmt.Errorf("补丁后的 sing-box 配置必须是 JSON 对象")
	}
	if bytes.Equal(raw, result) {
		return base, changes, nil
	}
	var formatted bytes.Buffer
	if err := json.Indent(&formatted, result, "", "  "); err != nil {
		return "", nil, fmt.Errorf("补丁后的配置格式无效")
	}
	return formatted.String(), changes, nil
}

func (p Patch) apply(raw []byte, changes []Change) ([]byte, error) {
	options := jsonpatch.NewApplyOptions()
	options.SupportNegativeIndices = false
	options.AccumulatedCopySizeLimit = maxCopyBytes
	limit := len(raw) + maxCopyBytes + MaxBytes
	start := 0
	for i, change := range p.Changes {
		selector := p.selectors[i]
		if selector == nil && !needsIndividualApply(change) {
			continue
		}
		next, err := p.applyBatch(raw, options, start, i)
		if err != nil {
			return nil, err
		}
		operation := p.operations[i]
		resolved := change
		fail := p.operationError(i)
		if selector != nil {
			operation, resolved, err = resolveSelection(next, selector, operation, change)
			if err != nil {
				return nil, fmt.Errorf("配置补丁第 %d 条：%w", i+1, err)
			}
			changes[i].Path = resolved.Path
			changes[i].MatchedPath = resolved.MatchedPath
		}
		raw, err = applyOperation(next, options, operation, resolved, fail)
		if err != nil {
			return nil, err
		}
		if len(raw) > limit {
			return nil, fmt.Errorf("补丁后的配置增长超出 4 MiB")
		}
		start = i + 1
	}
	result, err := p.applyBatch(raw, options, start, len(p.operations))
	if len(result) > limit {
		return nil, fmt.Errorf("补丁后的配置增长超出 4 MiB")
	}
	return result, err
}

func needsIndividualApply(change Change) bool {
	if change.Op == "test" || change.Path == "" || ((change.Op == "copy" || change.Op == "move") && change.From == "") {
		return true
	}
	// 库接受部分非标准数组下标。仅在这些记号出现时解析实际的父容器，
	// 以保留 JSON 对象中例如 "01" 这样的合法成员名。
	for _, pointer := range []string{change.Path, change.From} {
		for _, token := range strings.Split(pointer, "/") {
			if index, err := strconv.Atoi(token); err == nil && (index < 0 || token != strconv.Itoa(index)) {
				return true
			}
		}
	}
	return false
}

func applyOperation(raw []byte, options *jsonpatch.ApplyOptions, operation jsonpatch.Operation, change Change, fail error) ([]byte, error) {
	switch change.Op {
	case "test":
		if !testValue(raw, change.Path, *operation["value"]) {
			return nil, fail
		}
		return raw, nil
	case "copy", "move":
		value, err := pointerValue(raw, change.From)
		if err != nil {
			return nil, fail
		}
		if change.Op == "move" {
			if change.From == change.Path {
				return raw, nil
			}
			raw, err = (jsonpatch.Patch{{"op": rawString("remove"), "path": rawString(change.From)}}).ApplyWithOptions(raw, options)
			if err != nil {
				return nil, fail
			}
		}
		if change.Path == "" {
			return value, nil
		}
		if len(value) > maxCopyBytes || hasInvalidArrayIndex(raw, change.Path) {
			return nil, fail
		}
		next, err := (jsonpatch.Patch{{"op": rawString("add"), "path": rawString(change.Path), "value": &value}}).ApplyWithOptions(raw, options)
		if err != nil {
			return nil, fail
		}
		return next, nil
	default:
		if change.Path == "" {
			if change.Op != "add" && len(raw) == 0 {
				return nil, fail
			}
			if change.Op == "remove" {
				return nil, nil
			}
			return bytes.TrimSpace(*operation["value"]), nil
		}
		if len(raw) == 0 || hasInvalidArrayIndex(raw, change.Path) {
			return nil, fail
		}
		next, err := (jsonpatch.Patch{operation}).ApplyWithOptions(raw, options)
		if err != nil {
			return nil, fail
		}
		return next, nil
	}
}

func rawString(value string) *json.RawMessage {
	encoded, _ := json.Marshal(value)
	raw := json.RawMessage(encoded)
	return &raw
}

func (p Patch) applyBatch(raw []byte, options *jsonpatch.ApplyOptions, start, end int) ([]byte, error) {
	if start == end {
		return raw, nil
	}
	if len(raw) == 0 {
		return nil, p.operationError(start)
	}
	result, err := p.operations[start:end].ApplyWithOptions(raw, options)
	if err == nil {
		return result, nil
	}
	// 库的错误可能包含字段值。用前缀查找失败操作，仅返回序号和路径。
	left, right := start, end-1
	for left < right {
		middle := left + (right-left)/2
		if _, err := p.operations[start:middle+1].ApplyWithOptions(raw, options); err != nil {
			right = middle
		} else {
			left = middle + 1
		}
	}
	return nil, p.operationError(left)
}

func (p Patch) operationError(index int) error {
	change := p.Changes[index]
	if p.selectors[index] != nil {
		return fmt.Errorf("配置补丁第 %d 条已命中节点，但 %s 失败，请检查相对路径或目标值", index+1, change.Op)
	}
	path := []rune(change.Path)
	if len(path) > 160 {
		path = path[:160]
	}
	return fmt.Errorf("JSON Patch 第 %d 条操作 %s %q 失败，请检查路径和目标值", index+1, change.Op, string(path))
}

var pointerUnescape = strings.NewReplacer("~1", "/", "~0", "~")
var errInvalidIndex = errors.New("invalid array index")
var errMissingValue = errors.New("missing value")

func pointerValue(raw []byte, path string) (json.RawMessage, error) {
	value := json.RawMessage(raw)
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	if path == "" {
		parts = nil
	}
	for _, part := range parts {
		key := pointerUnescape.Replace(part)
		switch {
		case len(value) == 0:
			return nil, errMissingValue
		case value[0] == '{':
			var object map[string]json.RawMessage
			if json.Unmarshal(value, &object) != nil {
				return nil, errMissingValue
			}
			value = object[key]
		case value[0] == '[':
			var array []json.RawMessage
			if key != "-" && !arrayIndex.MatchString(key) {
				return nil, errInvalidIndex
			}
			index, err := strconv.Atoi(key)
			if err != nil || json.Unmarshal(value, &array) != nil || index >= len(array) {
				return nil, errMissingValue
			}
			value = array[index]
		default:
			return nil, errMissingValue
		}
	}
	if len(value) == 0 {
		return nil, errMissingValue
	}
	return value, nil
}

func hasInvalidArrayIndex(raw []byte, path string) bool {
	_, err := pointerValue(raw, path)
	return errors.Is(err, errInvalidIndex)
}

func testValue(raw []byte, path string, expected json.RawMessage) bool {
	// RFC 6902 的 test 要求路径存在，并按数值而非数字的文本形式比较。
	value, err := pointerValue(raw, path)
	if err != nil {
		return false
	}
	actual, err := comparableJSON(value)
	if err != nil {
		return false
	}
	want, err := comparableJSON(expected)
	return err == nil && reflect.DeepEqual(actual, want)
}

func comparableJSON(raw []byte) (any, error) {
	var value any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	return normalizeNumbers(value), nil
}

func normalizeNumbers(value any) any {
	switch node := value.(type) {
	case json.Number:
		return normalizeNumber(node)
	case map[string]any:
		for key, entry := range node {
			node[key] = normalizeNumbers(entry)
		}
	case []any:
		for index, entry := range node {
			node[index] = normalizeNumbers(entry)
		}
	}
	return value
}

func normalizeNumber(number json.Number) json.Number {
	digits := string(number)
	var exponent big.Int
	if i := strings.IndexAny(digits, "eE"); i >= 0 {
		exponent.SetString(digits[i+1:], 10)
		digits = digits[:i]
	}
	digits, negative := strings.CutPrefix(digits, "-")
	whole, fraction, _ := strings.Cut(digits, ".")
	digits = strings.TrimLeft(whole+fraction, "0")
	if digits == "" {
		return "0"
	}
	trimmed := strings.TrimRight(digits, "0")
	exponent.Add(&exponent, big.NewInt(int64(len(digits)-len(trimmed)-len(fraction))))
	if negative {
		trimmed = "-" + trimmed
	}
	return json.Number(trimmed + "e" + exponent.String())
}
