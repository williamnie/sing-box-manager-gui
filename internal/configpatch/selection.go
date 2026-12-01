package configpatch

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"

	jsonpatch "github.com/evanphx/json-patch/v5"
	"github.com/theory/jsonpath"
	"github.com/theory/jsonpath/spec"
)

func parseSelection(operation jsonpatch.Operation, expression *json.RawMessage, change *Change) (*jsonpath.Path, error) {
	var query string
	if json.Unmarshal(*expression, &query) != nil || query == "" {
		return nil, fmt.Errorf("select 必须是 JSONPath 字符串")
	}
	selector, err := jsonpath.Parse(query)
	if err != nil {
		return nil, fmt.Errorf("select 语法无效，请检查 JSONPath 筛选表达式")
	}
	path, hasPath := operation["path"]
	if hasPath {
		var ok bool
		change.Path, ok = readPointer(path)
		if !ok {
			return nil, fmt.Errorf("path 必须是以命中节点为起点的 JSON Pointer")
		}
	}
	if _, exists := operation["from"]; exists {
		return nil, fmt.Errorf("select 操作不支持 from")
	}
	switch change.Op {
	case "add":
		if change.Path == "" {
			return nil, fmt.Errorf("select 与 add 搭配时需要相对 path，可用 /- 追加到命中的数组")
		}
	case "replace", "test", "remove":
	case "insert_before", "insert_after":
		if hasPath {
			return nil, fmt.Errorf("%s 直接使用 select 选中的数组元素，请省略 path", change.Op)
		}
	default:
		return nil, fmt.Errorf("select 支持 add、replace、remove、test、insert_before 和 insert_after")
	}
	if _, exists := operation["value"]; !exists && change.Op != "remove" {
		return nil, fmt.Errorf("缺少 value")
	}
	return selector, nil
}

func resolveSelection(raw []byte, selector *jsonpath.Path, operation jsonpatch.Operation, change Change) (jsonpatch.Operation, Change, error) {
	var document any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&document); err != nil {
		return nil, change, fmt.Errorf("无法在当前配置中解析 select")
	}
	matches := selectDistinctLocations(selector, document)
	if len(matches) != 1 {
		return nil, change, fmt.Errorf("select 命中 %d 个节点，需要恰好命中 1 个", len(matches))
	}
	location := matches[0].Path
	matchedPath := location.Pointer()
	change.MatchedPath = &matchedPath
	change.Path = matchedPath + change.Path
	if change.Op == "insert_before" || change.Op == "insert_after" {
		if len(location) == 0 {
			return nil, change, fmt.Errorf("%s 需要选中一个数组元素", change.Op)
		}
		parent := location[:len(location)-1]
		index, ok := location[len(parent)].(spec.Index)
		if !ok {
			return nil, change, fmt.Errorf("%s 需要选中一个数组元素", change.Op)
		}
		if change.Op == "insert_after" {
			index++
		}
		change.Path = parent.Pointer() + "/" + strconv.Itoa(int(index))
		change.Op = "add"
	}
	resolved := jsonpatch.Operation{"op": rawString(change.Op), "path": rawString(change.Path)}
	if value, exists := operation["value"]; exists {
		resolved["value"] = value
	}
	return resolved, change, nil
}

func selectDistinctLocations(selector *jsonpath.Path, document any) jsonpath.LocatedNodeList {
	// A patch only cares about distinct locations. Discard duplicate inputs at
	// each step so overlapping selectors do not repeatedly scan the same node.
	nodes := jsonpath.LocatedNodeList{{Node: document}}
	for _, segment := range selector.Query().Segments() {
		var next jsonpath.LocatedNodeList
		for _, node := range nodes {
			next = append(next, segment.SelectLocated(node.Node, document, node.Path)...)
		}
		nodes = next.Deduplicate()
		if len(nodes) == 0 {
			break
		}
	}
	return nodes
}
